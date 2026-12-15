use super::*;
use crate::Transfer;
use std::{io::BufRead, os::unix::net::UnixListener};
use tungstenite::handshake::server::{Request, Response};

const CAP: NonZeroUsize = NonZeroUsize::new(16).unwrap();

#[test]
fn unix_paths_are_literal_not_urls_or_test_endpoints() {
    for address in [
        "unix:",
        "unix:/",
        "unix:file",
        "unix:///tmp/s",
        "unix://user:pass@host/s",
        "UNIX:/tmp/s",
        "unix:/tmp/s?x",
        "unix:/tmp/s#fragment",
        "unix:/tmp/../s",
        "unix:/tmp/s\0",
        "http://localhost/ws",
        "ws://localhost/ws",
    ] {
        assert!(
            matches!(NativeLink::new(address, CAP), Err(Failure::Protocol(_))),
            "{address}"
        );
    }
    assert!(NativeLink::for_loopback_test("unix:/tmp/s", CAP, Some("owner")).is_err());
}

fn fixture() -> (tempfile::TempDir, UnixListener, NativeLink) {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("a %20");
    let listener = UnixListener::bind(&path).unwrap();
    let link = NativeLink::new(&format!("unix:{}", path.display()), CAP).unwrap();
    (dir, listener, link)
}

#[test]
fn unix_upgrade_exchange_drop_reopen_and_refusal() {
    let (_dir, listener, mut link) = fixture();
    let server = thread::spawn(move || {
        for refused in [false, true] {
            let (socket, _) = listener.accept().unwrap();
            socket.set_read_timeout(Some(DIAL)).unwrap();
            let result =
                tungstenite::accept_hdr(socket, |request: &Request, response: Response| {
                    assert_eq!(request.uri().path(), "/ws");
                    assert_eq!(request.headers()["host"], "localhost");
                    for header in ["origin", "authorization", "x-test-owner"] {
                        assert!(!request.headers().contains_key(header));
                    }
                    if refused {
                        return Err(tungstenite::http::Response::builder()
                            .status(403)
                            .body(None)
                            .unwrap());
                    }
                    Ok(response)
                });
            if !refused {
                let mut ws = result.unwrap();
                assert_eq!(ws.read().unwrap(), Message::text("request"));
                ws.send(Message::text("response")).unwrap();
            }
        }
    });
    for refused in [false, true] {
        let inbox = Inbox::new(CAP);
        let (wake, events) = mpsc::sync_channel(1);
        inbox.set_waker(wake);
        link.open(inbox.clone()).unwrap();
        let end = Instant::now() + 2 * DIAL;
        let mut received = false;
        loop {
            events
                .recv_timeout(end.saturating_duration_since(Instant::now()))
                .unwrap();
            let failure = inbox.failure();
            while let Some(frame) = inbox.pop() {
                match frame {
                    Inbound::Upgrading => (),
                    Inbound::Opened => link.send(Outbound::Text("request".into())).unwrap(),
                    Inbound::Text(text) if text == "response" => received = true,
                    _ => panic!("unexpected frame"),
                }
            }
            if let Some(cause) = failure {
                if refused {
                    assert_eq!(cause, Failure::Refused(Refusal::Http(403)));
                } else {
                    assert!(
                        received && matches!(cause, Failure::Transport(_)),
                        "{cause:?}"
                    );
                }
                break;
            }
        }
    }
    server.join().unwrap();
}

#[test]
fn unix_media_uses_only_the_native_http_headers() {
    let (_dir, listener, link) = fixture();
    let server = thread::spawn(move || {
        let (mut socket, _) = listener.accept().unwrap();
        socket.set_read_timeout(Some(DIAL)).unwrap();
        let lines: Vec<_> = io::BufReader::new(&socket)
            .lines()
            .map(Result::unwrap)
            .take_while(|s| !s.is_empty())
            .collect();
        assert_eq!(
            lines,
            [
                "GET /api/v1/media/med_abcdefghijklmnop HTTP/1.1",
                "Host: localhost",
                "Connection: close"
            ]
        );
        socket
            .write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\na\0b")
            .unwrap();
    });
    let bytes = link
        .transfer()
        .unwrap()
        .media("med_abcdefghijklmnop")
        .recv_timeout(2 * DIAL)
        .unwrap()
        .unwrap();
    assert_eq!(bytes, b"a\0b");
    server.join().unwrap();
}
