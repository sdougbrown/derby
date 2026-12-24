use super::{LocalProbe, LocalProbeReason as Reason};
use crate::{HostError, host::valid_label, local_endpoint};
use rustix::{
    event::{PollFd, PollFlags, poll},
    fs::{Mode, OFlags, open},
    io::{Errno, FdFlags, fcntl_setfd},
    net::{self, AddressFamily, SocketAddrUnix, SocketType},
    process::{Pid, Signal, geteuid, kill_process},
};
use serde::Deserialize;
use std::{
    env, fs,
    io::{self, Read, Write},
    os::unix::{
        fs::{FileTypeExt, MetadataExt},
        net::UnixStream,
    },
    path::{Path, PathBuf},
    time::{Duration, Instant},
};

fn absolute_env(key: &str) -> Option<PathBuf> {
    env::var_os(key)
        .map(PathBuf::from)
        .filter(|p| p.is_absolute())
}

pub fn default_local_socket() -> Result<PathBuf, HostError> {
    let mac = cfg!(target_os = "macos");
    let dir = absolute_env(if mac { "TMPDIR" } else { "XDG_RUNTIME_DIR" });
    socket_path(mac, dir, env::home_dir(), geteuid().as_raw())
}

fn socket_path(
    mac: bool,
    runtime: Option<PathBuf>,
    home: Option<PathBuf>,
    uid: u32,
) -> Result<PathBuf, HostError> {
    let runtime = runtime
        .filter(|p| p.is_absolute())
        .map(|p| fs::canonicalize(&p).unwrap_or(p));
    let dir = if mac {
        runtime.map(|p| p.join(format!("derby-{uid}")))
    } else {
        runtime
            .or_else(|| home.filter(|p| p.is_absolute()).map(|p| p.join(".run")))
            .map(|p| p.join("derby"))
    }
    .ok_or(HostError::LocalUnavailable)?;
    let socket = dir.join("derbyd.sock");
    local_endpoint(&socket)?;
    Ok(socket)
}

/// The machine's short hostname, safe to show as a local host label.
pub fn local_host_name() -> Option<String> {
    let uname = rustix::system::uname();
    let raw = uname.nodename().to_str().ok()?.trim();
    let name = raw.split('.').next().unwrap_or(raw).trim();
    (!name.is_empty()).then(|| name.to_owned())
}

/// Filesystem heuristic only: an owner-executable managed binary does not prove
/// the service is registered, enabled or running.
pub fn local_installed() -> bool {
    install_root(
        env::var_os("DERBY_CONFIG_ROOT").map(PathBuf::from),
        env::home_dir(),
    )
    .is_some_and(|root| installed_at(&root))
}

fn install_root(config_override: Option<PathBuf>, home: Option<PathBuf>) -> Option<PathBuf> {
    config_override.filter(|p| p.is_absolute()).or_else(|| {
        home.filter(|p| p.is_absolute())
            .map(|p| p.join(".derby-v2/config"))
    })
}

fn installed_at(root: &Path) -> bool {
    fs::symlink_metadata(root.join("service-v2/derbyd"))
        .is_ok_and(|m| m.is_file() && m.uid() == geteuid().as_raw() && m.mode() & 0o100 != 0)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Discovery {
    version: u32,
    pid: u32,
    socket: PathBuf,
    state_root: PathBuf,
    started_at: String,
    build_version: String,
    #[serde(default)]
    binary_path: Option<PathBuf>,
    #[serde(default)]
    binary_sha256: Option<String>,
}

fn valid_sha256(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'))
}

/// Ask the local daemon to stop. Discovery metadata is owner-only, and the
/// kernel only permits signaling processes owned by this user.
pub fn terminate_process(pid: u32) -> Result<(), String> {
    if pid < 2 {
        return Err("invalid derbyd pid".into());
    }
    let raw = i32::try_from(pid).map_err(|_| "invalid derbyd pid".to_owned())?;
    let Some(pid) = Pid::from_raw(raw) else {
        return Err("invalid derbyd pid".into());
    };
    match kill_process(pid, Signal::TERM) {
        Ok(()) | Err(Errno::SRCH) => Ok(()),
        Err(err) => Err(format!("cannot stop derbyd: {err}")),
    }
}

fn private(meta: &fs::Metadata) -> bool {
    meta.uid() == geteuid().as_raw() && meta.mode() & 0o7777 == 0o600
}

fn discover(socket: &Path) -> Result<Discovery, Reason> {
    let path = socket.with_file_name("local.json");
    let meta = fs::symlink_metadata(&path).map_err(|e| match e.kind() {
        io::ErrorKind::NotFound => Reason::DiscoveryMissing,
        _ => Reason::DiscoveryUnsafe,
    })?;
    if !meta.is_file() || !private(&meta) {
        return Err(Reason::DiscoveryUnsafe);
    }
    // Recheck the opened file, including its identity, before reading any bytes.
    let flags = OFlags::RDONLY | OFlags::NOFOLLOW | OFlags::NONBLOCK | OFlags::CLOEXEC;
    let fd = open(&path, flags, Mode::empty()).map_err(|_| Reason::DiscoveryUnsafe)?;
    let file = fs::File::from(fd);
    let opened = file.metadata().map_err(|_| Reason::DiscoveryUnsafe)?;
    if !opened.is_file()
        || !private(&opened)
        || opened.dev() != meta.dev()
        || opened.ino() != meta.ino()
    {
        return Err(Reason::DiscoveryUnsafe);
    }
    const LIMIT: u64 = 4096;
    if opened.len() > LIMIT {
        return Err(Reason::DiscoveryInvalid);
    }
    let mut data = Vec::new();
    file.take(LIMIT + 1)
        .read_to_end(&mut data)
        .map_err(|_| Reason::DiscoveryInvalid)?;
    if data.len() > LIMIT as usize {
        return Err(Reason::DiscoveryInvalid);
    }
    let crate::Object(d): crate::Object<Discovery> =
        serde_json::from_slice(&data).map_err(|_| Reason::DiscoveryInvalid)?;
    let started = chrono::DateTime::parse_from_rfc3339(&d.started_at)
        .map_err(|_| Reason::DiscoveryInvalid)?;
    if d.version != 1
        || d.pid == 0
        || d.socket.as_os_str() != socket.as_os_str()
        || !d.state_root.is_absolute()
        || started.offset().local_minus_utc() != 0
        || !valid_label(&d.build_version, 128)
        || d.binary_sha256
            .as_deref()
            .is_some_and(|sha| !valid_sha256(sha))
    {
        return Err(Reason::DiscoveryInvalid);
    }
    Ok(d)
}

/// Probe synchronously. Discovery metadata alone is never evidence of liveness.
pub fn probe_local(socket: &Path) -> LocalProbe {
    let mut result = LocalProbe {
        installed: local_installed(),
        ..LocalProbe::default()
    };
    let Ok(endpoint) = local_endpoint(socket) else {
        result.reason = Some(Reason::DiscoveryInvalid);
        return result;
    };
    result.endpoint = Some(endpoint);
    match discover(socket) {
        Ok(d) => {
            result.pid = Some(d.pid);
            result.version = Some(d.build_version);
            result.state_root = Some(d.state_root);
            result.binary_path = d.binary_path;
            result.binary_sha256 = d.binary_sha256;
            result.reason = health(socket).err();
            result.running = result.reason.is_none();
        }
        Err(reason) => result.reason = Some(reason),
    }
    result
}

fn remaining(deadline: Instant) -> Result<Duration, Reason> {
    deadline
        .checked_duration_since(Instant::now())
        .ok_or(Reason::Unreachable)
}

fn connect(socket: &Path, deadline: Instant) -> Result<UnixStream, Reason> {
    let addr = SocketAddrUnix::new(socket).map_err(|_| Reason::Unreachable)?;
    let fd = net::socket(AddressFamily::UNIX, SocketType::STREAM, None)
        .map_err(|_| Reason::Unreachable)?;
    fcntl_setfd(&fd, FdFlags::CLOEXEC).map_err(|_| Reason::Unreachable)?;
    let stream = UnixStream::from(fd);
    // A blocking Unix connect can hang indefinitely when the listener's queue fills.
    stream
        .set_nonblocking(true)
        .map_err(|_| Reason::Unreachable)?;
    match net::connect(&stream, &addr) {
        Ok(()) => (),
        Err(Errno::INPROGRESS) => {
            let mut fds = [PollFd::new(&stream, PollFlags::OUT)];
            let timeout = remaining(deadline)?
                .try_into()
                .map_err(|_| Reason::Unreachable)?;
            if poll(&mut fds, Some(&timeout)) != Ok(1) || !matches!(stream.take_error(), Ok(None)) {
                return Err(Reason::Unreachable);
            }
        }
        Err(_) => return Err(Reason::Unreachable),
    }
    stream
        .set_nonblocking(false)
        .map_err(|_| Reason::Unreachable)?;
    Ok(stream)
}

fn health(socket: &Path) -> Result<(), Reason> {
    let meta = fs::symlink_metadata(socket).map_err(|e| match e.kind() {
        io::ErrorKind::NotFound => Reason::SocketMissing,
        _ => Reason::SocketUnsafe,
    })?;
    if !meta.file_type().is_socket() || !private(&meta) {
        return Err(Reason::SocketUnsafe);
    }
    let deadline = Instant::now() + Duration::from_secs(2);
    let mut stream = connect(socket, deadline)?;
    stream
        .set_write_timeout(Some(remaining(deadline)?))
        .map_err(|_| Reason::Unreachable)?;
    stream
        .write_all(b"GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        .map_err(|_| Reason::Unreachable)?;
    let mut buf = [0; 4096];
    let mut end = 0;
    while end < buf.len() {
        stream
            .set_read_timeout(Some(remaining(deadline)?))
            .map_err(|_| Reason::Unreachable)?;
        let n = stream
            .read(&mut buf[end..])
            .map_err(|_| Reason::Unreachable)?;
        if n == 0 {
            break;
        }
        end += n;
        let mut headers = [httparse::EMPTY_HEADER; 64];
        let mut response = httparse::Response::new(&mut headers);
        if response
            .parse(&buf[..end])
            .map_err(|_| Reason::BadResponse)?
            .is_complete()
        {
            if !buf.starts_with(b"HTTP/1.1 ") {
                return Err(Reason::BadResponse);
            }
            return match response.code {
                Some(204) => Ok(()),
                Some(code @ 100..=599) => Err(Reason::Unhealthy(code)),
                _ => Err(Reason::BadResponse),
            };
        }
    }
    Err(Reason::BadResponse)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::{PermissionsExt, symlink};

    #[test]
    fn platform_socket_paths_require_absolute_roots() {
        let path = |mac, runtime: Option<&str>| {
            socket_path(mac, runtime.map(PathBuf::from), Some("/home/me".into()), 42)
        };
        assert_eq!(
            path(false, Some("/run/user/42")).unwrap(),
            Path::new("/run/user/42/derby/derbyd.sock")
        );
        for runtime in [None, Some("relative")] {
            assert_eq!(
                path(false, runtime).unwrap(),
                Path::new("/home/me/.run/derby/derbyd.sock")
            );
            assert!(path(true, runtime).is_err());
        }
        assert_eq!(
            path(true, Some("/tmp/")).unwrap(),
            Path::new("/tmp/derby-42/derbyd.sock")
        );
        assert!(socket_path(false, None, None, 42).is_err());
    }

    #[test]
    fn mac_socket_path_uses_the_canonical_runtime_directory() {
        let base = tempfile::tempdir().unwrap();
        let real = base.path().join("real");
        fs::create_dir(&real).unwrap();
        let link = base.path().join("link");
        symlink(&real, &link).unwrap();
        let expected = fs::canonicalize(&real)
            .unwrap()
            .join("derby-42/derbyd.sock");
        assert_eq!(
            socket_path(true, Some(link), Some("/home/me".into()), 42).unwrap(),
            expected
        );
    }

    #[test]
    fn local_install_root_matches_the_app_local_service() {
        assert_eq!(
            install_root(Some("/config".into()), Some("/home/me".into())),
            Some(PathBuf::from("/config"))
        );
        assert_eq!(
            install_root(Some("relative".into()), Some("/home/me".into())),
            Some(PathBuf::from("/home/me/.derby-v2/config"))
        );
        assert_eq!(install_root(None, None), None);
    }

    #[test]
    fn installation_requires_a_real_owner_executable() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        let binary = root.join("service-v2/derbyd");
        assert!(!installed_at(root));
        fs::create_dir(binary.parent().unwrap()).unwrap();
        fs::write(&binary, "").unwrap();
        assert!(!installed_at(root));
        fs::set_permissions(&binary, fs::Permissions::from_mode(0o700)).unwrap();
        assert!(installed_at(root));
        let other = root.join("other");
        fs::rename(&binary, &other).unwrap();
        symlink(other, binary).unwrap();
        assert!(!installed_at(root));
    }

    fn write_discovery(socket: &Path, extra: &str) {
        let path = socket.with_file_name("local.json");
        let json = format!(
            r#"{{"version":1,"pid":1234,"socket":"{}","state_root":"/state","started_at":"2026-12-22T12:00:00Z","build_version":"1.2.3"{extra}}}"#,
            socket.display()
        );
        fs::write(&path, json).unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
    }

    #[test]
    fn discovery_accepts_optional_binary_metadata_and_validates_sha256() {
        let dir = tempfile::tempdir().unwrap();
        let socket = dir.path().join("derbyd.sock");
        write_discovery(&socket, "");
        let legacy = discover(&socket).unwrap();
        assert!(legacy.binary_path.is_none() && legacy.binary_sha256.is_none());

        let sha = "a".repeat(64);
        let valid = format!(
            r#"{{"version":1,"pid":1234,"socket":"{}","state_root":"/state","started_at":"2026-12-22T12:00:00Z","build_version":"1.2.3","binary_path":"/opt/derby/derbyd","binary_sha256":"{sha}"}}"#,
            socket.display()
        );
        fs::write(socket.with_file_name("local.json"), valid).unwrap();
        let parsed = discover(&socket).unwrap();
        assert_eq!(
            parsed.binary_path.as_deref(),
            Some(Path::new("/opt/derby/derbyd"))
        );
        assert_eq!(parsed.binary_sha256.as_deref(), Some(sha.as_str()));

        for bad in ["A".repeat(64), "a".repeat(63), "g".repeat(64)] {
            write_discovery(&socket, &format!(r#","binary_sha256":"{bad}""#));
            assert!(matches!(discover(&socket), Err(Reason::DiscoveryInvalid)));
        }
    }

    #[test]
    fn terminate_process_stops_a_child() {
        let mut child = std::process::Command::new("sleep")
            .arg("30")
            .spawn()
            .unwrap();
        terminate_process(child.id()).unwrap();
        let deadline = Instant::now() + Duration::from_secs(5);
        loop {
            if child.try_wait().unwrap().is_some() {
                break;
            }
            if Instant::now() >= deadline {
                let _ = child.kill();
                panic!("child still running after SIGTERM");
            }
            std::thread::sleep(Duration::from_millis(20));
        }
        assert!(terminate_process(0).is_err());
    }
}
