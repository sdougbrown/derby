use super::*;
use std::{
    io::{self, Cursor, Read},
    net::TcpListener,
};
use tungstenite::protocol::Role;

const LIMIT: Duration = Duration::from_secs(3);

#[test]
fn close_1008_remains_refusal_with_output_queued() {
    struct BlockedWriter(Cursor<&'static [u8]>);
    impl Read for BlockedWriter {
        fn read(&mut self, buf: &mut [u8]) -> io::Result<usize> {
            self.0.read(buf)
        }
    }
    impl Write for BlockedWriter {
        fn write(&mut self, _: &[u8]) -> io::Result<usize> {
            Err(ErrorKind::WouldBlock.into())
        }
        fn flush(&mut self) -> io::Result<()> {
            Err(ErrorKind::WouldBlock.into())
        }
    }
    let socket = WebSocket::from_raw_socket(
        BlockedWriter(Cursor::new(b"\x88\x10\x03\xf0owner required")),
        Role::Client,
        None,
    );
    let inbox = Inbox::new(NonZeroUsize::new(8).unwrap());
    let control = Control::default();
    control.queued.store(2, Release);
    let (send, outbound) = mpsc::sync_channel(2);
    send.send(Outbound::Text("in flight".into())).unwrap();
    send.send(Outbound::Text("queued".into())).unwrap();
    drive_socket(socket, &control, &inbox, &outbound).unwrap();
    assert_eq!(
        inbox.failure(),
        Some(Failure::Refused(Refusal::PolicyClose {
            code: 1008,
            reason: "owner required".into()
        }))
    );
    assert!(matches!(outbound.try_recv(), Ok(Outbound::Text(text)) if text == "queued"));
}

#[test]
fn blocked_resolver_respects_deadline_and_drops_late_socket_after_stop() {
    for stop in [false, true] {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let late = TcpStream::connect(listener.local_addr().unwrap()).unwrap();
        let (mut peer, _) = listener.accept().unwrap();
        peer.set_read_timeout(Some(LIMIT)).unwrap();
        let control = Arc::new(Control::default());
        let worker = control.clone();
        let (start, started) = mpsc::channel();
        let (release, gate) = mpsc::channel();
        let (done, result) = mpsc::channel();
        let dialer = thread::spawn(move || {
            let outcome = dial(
                &worker,
                Arc::default(),
                Instant::now()
                    + if stop {
                        LIMIT
                    } else {
                        Duration::from_millis(50)
                    },
                move |_| {
                    start.send(()).unwrap();
                    gate.recv_timeout(LIMIT).unwrap();
                    Ok(late)
                },
            );
            done.send(outcome.map(drop)).unwrap();
        });
        started.recv_timeout(LIMIT).unwrap();
        if stop {
            control.stop();
        }
        let observed = result.recv_timeout(Duration::from_millis(500));
        release.send(()).unwrap();
        dialer.join().unwrap();
        assert_eq!(
            observed,
            Ok(Err(if stop {
                Failure::Stopped
            } else {
                Failure::HandshakeTimeout
            }))
        );
        assert_eq!(
            peer.read(&mut [0u8; 1]).map_err(|e| e.kind()),
            Ok::<_, io::ErrorKind>(0)
        );
    }
}
