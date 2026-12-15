#![cfg(unix)]

use derby_hosts::{LocalProbe, LocalProbeReason::*, probe_local};
use serde_json::{Value, json};
use std::{
    fs,
    io::{Read, Write},
    os::unix::{
        fs::{PermissionsExt, symlink},
        net::UnixListener,
    },
    path::{Path, PathBuf},
    thread,
    time::Duration,
};

fn mode(path: &Path, bits: u32) {
    fs::set_permissions(path, fs::Permissions::from_mode(bits)).unwrap();
}

fn fixture() -> (tempfile::TempDir, PathBuf, PathBuf) {
    let dir = tempfile::tempdir().unwrap();
    let socket = dir.path().join("s");
    let file = dir.path().join("local.json");
    let json = json!({"version":1,"pid":73,"socket":socket,"state_root":"/state","started_at":"2026-12-14T09:08:07.123Z","build_version":"beta"});
    fs::write(&file, json.to_string()).unwrap();
    mode(&file, 0o600);
    (dir, socket, file)
}

fn listen(path: &Path) -> UnixListener {
    let listener = UnixListener::bind(path).unwrap();
    mode(path, 0o600);
    listener
}

fn responding(response: &[u8]) -> LocalProbe {
    let (_dir, socket, file) = fixture();
    let before = fs::read(&file).unwrap();
    let listener = listen(&socket);
    let probe = thread::scope(|scope| {
        let client = scope.spawn(|| probe_local(&socket));
        use rustix::event::{PollFd, PollFlags, poll};
        let timeout = Duration::from_secs(10);
        let mut fds = [PollFd::new(&listener, PollFlags::IN)];
        assert_eq!(
            poll(&mut fds, Some(&timeout.try_into().unwrap())).unwrap(),
            1,
            "health request missing"
        );
        let (mut stream, _) = listener.accept().unwrap();
        stream.set_read_timeout(Some(timeout)).unwrap();
        let mut request = [0; 256];
        let mut end = 0;
        while !request[..end].ends_with(b"\r\n\r\n") {
            let n = stream.read(&mut request[end..]).unwrap();
            assert!(n > 0);
            end += n;
        }
        assert_eq!(
            &request[..end],
            b"GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
        );
        if response.is_empty() {
            assert_eq!(
                stream.read(&mut request).unwrap(),
                0,
                "probe must close on timeout"
            );
        } else {
            stream.write_all(response).unwrap();
        }
        drop(stream);
        client.join().unwrap()
    });
    assert_eq!(fs::read(file).unwrap(), before);
    assert!(socket.exists());
    assert_eq!(probe.endpoint, Some(format!("unix:{}", socket.display())));
    assert_eq!(probe.pid, Some(73));
    assert_eq!(probe.state_root, Some(PathBuf::from("/state")));
    assert_eq!(probe.version.as_deref(), Some("beta"));
    probe
}

#[test]
fn silent_server_is_unreachable() {
    let probe = responding(b"");
    assert!(!probe.running);
    assert_eq!(probe.reason, Some(Unreachable));
}

#[test]
fn only_healthy_http_11_is_running() {
    let live = responding(b"HTTP/1.1 204 No Content\r\nDate: now\r\n\r\n");
    assert!(live.running);
    assert_eq!(live.reason, None);
    let down = responding(b"HTTP/1.1 503 Service Unavailable\r\n\r\n");
    assert!(!down.running);
    assert_eq!(down.reason, Some(Unhealthy(503)));
    for invalid in [
        "HTTP/1.0 204 No Content\r\n\r\n",
        "NOT HTTP\r\n\r\n",
        "HTTP/1.1 2040\r\n\r\n",
        "HTTP/1.1 204 No Content\r\n",
        &format!("HTTP/1.1 204 {}\r\n\r\n", "A".repeat(4096)),
    ] {
        let bad = responding(invalid.as_bytes());
        assert!(!bad.running);
        assert_eq!(bad.reason, Some(BadResponse));
    }
}

#[test]
fn stale_discovery_never_proves_health() {
    let (_dir, socket, _) = fixture();
    assert_eq!(probe_local(&socket).reason, Some(SocketMissing));
    drop(listen(&socket));
    let stale = probe_local(&socket);
    assert_eq!(stale.reason, Some(Unreachable));
    assert_eq!(stale.pid, Some(73));
    assert!(!stale.running);
    assert!(socket.exists());
}

#[test]
fn unsafe_sockets_are_not_dialed() {
    let (dir, socket, _) = fixture();
    let _listener = listen(&socket);
    mode(&socket, 0o660);
    assert_eq!(probe_local(&socket).reason, Some(SocketUnsafe));
    mode(&socket, 0o600);
    let other = dir.path().join("other");
    fs::rename(&socket, &other).unwrap();
    symlink(other, &socket).unwrap();
    assert_eq!(probe_local(&socket).reason, Some(SocketUnsafe));
    fs::remove_file(&socket).unwrap();
    fs::write(&socket, "not a socket").unwrap();
    mode(&socket, 0o600);
    assert_eq!(probe_local(&socket).reason, Some(SocketUnsafe));
}

#[test]
fn missing_and_unsafe_discovery_are_distinct() {
    let (dir, socket, file) = fixture();
    mode(&file, 0o604);
    assert_eq!(probe_local(&socket).reason, Some(DiscoveryUnsafe));
    mode(&file, 0o600);
    let other = dir.path().join("other");
    fs::rename(&file, &other).unwrap();
    assert_eq!(probe_local(&socket).reason, Some(DiscoveryMissing));
    symlink(other, &file).unwrap();
    assert_eq!(probe_local(&socket).reason, Some(DiscoveryUnsafe));
}

#[test]
fn strict_discovery_checks_every_field_and_size() {
    let (_dir, socket, file) = fixture();
    let valid: Value = serde_json::from_slice(&fs::read(&file).unwrap()).unwrap();
    let invalid = |data: String| {
        fs::write(&file, data).unwrap();
        let probe = probe_local(&socket);
        assert_eq!(probe.reason, Some(DiscoveryInvalid));
        assert!(!probe.running);
        assert_eq!(probe.version, None);
    };
    invalid("{".into());
    invalid(json!([1, 73, socket, "/state", "2026-12-14T09:08:07Z", "beta"]).to_string());
    invalid(format!("{valid}{}", " ".repeat(4096)));
    for (key, value) in [
        ("version", json!(2)),
        ("pid", json!(0)),
        ("socket", json!("/other")),
        ("socket", json!(socket.with_file_name("./s"))),
        ("state_root", json!("relative")),
        ("started_at", json!("yesterday")),
        ("started_at", json!("2026-12-14T09:08:07-01:00")),
        ("build_version", json!(" ")),
        ("build_version", json!("A".repeat(512))),
        ("extra", Value::Null),
    ] {
        let mut data = valid.clone();
        data[key] = value;
        invalid(data.to_string());
    }
}
