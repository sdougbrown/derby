//! One worker and bounded queue, independent of the WebSocket owner. One
//! HTTP/1.1 exchange per connection: no retries, redirects, proxies or cookies.
use super::{Control, DIAL, Endpoint, Mode, NativeLink, Stream, dial};
use crate::{
    Transfer, TransferResult, TransferTicket,
    upload::{Failure, Metadata, Operation, Request},
};
use rustls::{ClientConfig, ClientConnection, RootCertStore, StreamOwned, pki_types::ServerName};
use std::{
    fs::File,
    io::{self, BufRead, BufReader, Read, Seek, Write},
    sync::{
        Arc,
        atomic::AtomicBool,
        mpsc::{self, Receiver, SyncSender},
    },
    time::{Duration, Instant},
};
use url::Position;

const MAX_JSON: usize = 64 * 1024;
const MAX_MEDIA: usize = 25 * 1024 * 1024;
const MAX_HEAD: usize = 16 * 1024;

type Task = Box<dyn FnOnce(Option<&Origin>) + Send>;
pub struct NativeTransfer(SyncSender<Task>);
struct Origin {
    endpoint: Endpoint,
    test_owner: Option<String>,
    busy: Arc<AtomicBool>,
}

impl NativeLink {
    pub fn transfer(&self) -> io::Result<NativeTransfer> {
        let origin = Origin {
            endpoint: self.endpoint.clone(),
            test_owner: self
                .test_owner
                .as_ref()
                .map(|v| v.to_str().unwrap_or_default().to_owned()),
            busy: Arc::default(),
        };
        let (tx, rx) = mpsc::sync_channel::<Task>(self.capacity.get());
        std::thread::Builder::new()
            .name("derby-link transfer".into())
            .spawn(move || {
                for task in rx {
                    task(Some(&origin));
                }
            })?;
        Ok(NativeTransfer(tx))
    }
}

impl NativeTransfer {
    fn queue<T: Send + 'static>(
        &self,
        f: impl FnOnce(TransferResult<&Origin>) -> T + Send + 'static,
    ) -> Receiver<T> {
        let (tx, rx) = mpsc::channel();
        let task: Task = Box::new(move |origin| {
            let _ = tx.send(f(origin.ok_or(Failure::Interrupted)));
        });
        if let Err(mpsc::TrySendError::Full(task) | mpsc::TrySendError::Disconnected(task)) =
            self.0.try_send(task)
        {
            task(None);
        }
        rx
    }
}

impl Transfer for NativeTransfer {
    fn upload(
        &self,
        request: Request,
        file: Option<File>,
    ) -> Receiver<(Request, TransferResult<Metadata>)> {
        self.queue(move |origin| {
            let result = origin.and_then(|o| o.upload(&request, file));
            (request, result)
        })
    }
    fn status(&self, id: &str) -> TransferTicket<Metadata> {
        let id = id.to_owned();
        self.queue(move |origin| origin?.status(&id))
    }
    fn media(&self, id: &str) -> TransferTicket<Vec<u8>> {
        let id = id.to_owned();
        self.queue(move |origin| {
            validate(&id, "med_")?;
            origin?.exchange(&format!("media/{id}"), Body::Empty, MAX_MEDIA)
        })
    }
}

fn validate(id: &str, prefix: &str) -> TransferResult<()> {
    if id.strip_prefix(prefix).is_some_and(|s| {
        (16..=32).contains(&s.len())
            && s.bytes()
                .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
    }) {
        Ok(())
    } else {
        Err(Failure::Interrupted)
    }
}
fn interrupted<E>(_: E) -> Failure {
    Failure::Interrupted
}
fn metadata(bytes: &[u8]) -> TransferResult<Metadata> {
    let mut envelope: serde_json::Value = serde_json::from_slice(bytes).map_err(interrupted)?;
    serde_json::from_value(envelope["data"].take()).map_err(interrupted)
}

enum Body<'a> {
    Empty,
    Reserve(&'a str, Vec<u8>),
    Put(File, u64),
}

impl Origin {
    fn status(&self, id: &str) -> TransferResult<Metadata> {
        validate(id, "upl_")?;
        metadata(&self.exchange(&format!("uploads/{id}"), Body::Empty, MAX_JSON)?)
    }
    fn upload(&self, request: &Request, file: Option<File>) -> TransferResult<Metadata> {
        let upload = request.upload();
        let bytes = match request.operation() {
            Operation::Reserve => {
                let json = serde_json::to_vec(&upload.file).map_err(interrupted)?;
                self.exchange("uploads", Body::Reserve(&upload.local_id, json), MAX_JSON)?
            }
            Operation::Status(id) => return self.status(id),
            Operation::Put(id) => {
                validate(id, "upl_")?;
                let mut file = file.ok_or(Failure::Interrupted)?;
                let meta = file.metadata().map_err(interrupted)?;
                let n = upload.file.size_bytes;
                if !meta.is_file() || meta.len() != n || !(1..=MAX_MEDIA as u64).contains(&n) {
                    return Err(Failure::Interrupted);
                }
                file.rewind().map_err(interrupted)?;
                self.exchange(&format!("uploads/{id}"), Body::Put(file, n), MAX_JSON)?
            }
        };
        metadata(&bytes)
    }
    fn stream(&self) -> TransferResult<Box<dyn Stream>> {
        let endpoint = self.endpoint.clone();
        let stream = dial(
            &Control::default(),
            self.busy.clone(),
            Instant::now() + DIAL,
            move |deadline| {
                endpoint.connect(
                    &Control::default(),
                    deadline,
                    Mode::Transfer(Duration::from_secs(60)),
                )
            },
        )
        .map_err(interrupted)?;
        let url = match &self.endpoint {
            Endpoint::Tcp(url) if url.scheme() == "wss" => url,
            _ => return Ok(stream),
        };
        let roots = RootCertStore::from_iter(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
        // Tungstenite initializes the process provider during the WSS upgrade.
        let provider = rustls::crypto::CryptoProvider::get_default().ok_or(Failure::Interrupted)?;
        let config = ClientConfig::builder_with_provider(provider.clone())
            .with_safe_default_protocol_versions()
            .map_err(interrupted)?
            .with_root_certificates(roots)
            .with_no_client_auth();
        let host = url.host_str().unwrap().trim_matches(['[', ']']).to_owned();
        let name = ServerName::try_from(host).map_err(interrupted)?;
        let client = ClientConnection::new(Arc::new(config), name).map_err(interrupted)?;
        Ok(Box::new(StreamOwned::new(client, stream)))
    }
    fn exchange(&self, path: &str, body: Body<'_>, limit: usize) -> TransferResult<Vec<u8>> {
        let (method, headers) = match &body {
            Body::Empty => ("GET", String::new()),
            Body::Reserve(key, json) => (
                "POST",
                format!(
                    "Idempotency-Key: {key}\r\nContent-Type: application/json\r\nContent-Length: {}\r\n",
                    json.len()
                ),
            ),
            Body::Put(_, n) => (
                "PUT",
                format!("Content-Type: application/octet-stream\r\nContent-Length: {n}\r\n"),
            ),
        };
        let authority = match &self.endpoint {
            Endpoint::Tcp(url) => &url[Position::BeforeHost..Position::AfterPort],
            #[cfg(unix)]
            Endpoint::Unix(_) => "localhost",
        };
        let owner = self
            .test_owner
            .as_ref()
            .map(|v| format!("X-Test-Owner: {v}\r\n"))
            .unwrap_or_default();
        let mut stream = self.stream()?;
        write!(stream,"{method} /api/v1/{path} HTTP/1.1\r\nHost: {authority}\r\nConnection: close\r\n{owner}{headers}\r\n").map_err(interrupted)?;
        match body {
            Body::Empty => (),
            Body::Reserve(_, json) => stream.write_all(&json).map_err(interrupted)?,
            Body::Put(file, n) => {
                if io::copy(&mut file.take(n), &mut stream).map_err(interrupted)? != n {
                    return Err(Failure::Interrupted);
                }
            }
        }
        stream.flush().map_err(interrupted)?;
        let (status, bytes) = response(stream, limit).map_err(interrupted)?;
        if status == if method == "GET" { 200 } else { 201 } {
            return Ok(bytes);
        }
        let envelope: serde_json::Value = serde_json::from_slice(&bytes).map_err(interrupted)?;
        let code = envelope["error"]["code"]
            .as_str()
            .ok_or(Failure::Interrupted)?
            .to_owned();
        Err(Failure::Server { status, code })
    }
}

fn response(stream: impl Read, limit: usize) -> io::Result<(u16, Vec<u8>)> {
    let invalid = || io::Error::other("invalid or oversized blob response");
    let mut reader = BufReader::new(stream);
    let mut head = Vec::new();
    while !head.ends_with(b"\r\n\r\n") {
        if reader
            .by_ref()
            .take((MAX_HEAD - head.len()) as u64)
            .read_until(b'\n', &mut head)?
            == 0
        {
            return Err(invalid());
        }
    }
    let mut headers = [httparse::EMPTY_HEADER; 64];
    let mut parsed = httparse::Response::new(&mut headers);
    if !parsed.parse(&head).map_err(io::Error::other)?.is_complete() {
        return Err(invalid());
    }
    let status = parsed.code.ok_or_else(invalid)?;
    let limit = if status == 200 { limit } else { MAX_JSON };
    let mut length = None;
    let mut chunked = false;
    for h in parsed.headers {
        if h.name.eq_ignore_ascii_case("content-length") {
            if length.is_some() || chunked {
                return Err(invalid());
            }
            length = Some(
                std::str::from_utf8(h.value)
                    .ok()
                    .and_then(|s| s.parse::<usize>().ok())
                    .ok_or_else(invalid)?,
            );
        } else if h.name.eq_ignore_ascii_case("transfer-encoding") {
            if length.is_some() || chunked || !h.value.eq_ignore_ascii_case(b"chunked") {
                return Err(invalid());
            }
            chunked = true;
        }
    }
    let mut bytes = Vec::new();
    loop {
        let size = if chunked {
            let mut line = Vec::new();
            reader.by_ref().take(128).read_until(b'\n', &mut line)?;
            match httparse::parse_chunk_size(&line).map_err(|_| invalid())? {
                httparse::Status::Complete((_, n)) => usize::try_from(n).map_err(|_| invalid())?,
                _ => return Err(invalid()),
            }
        } else {
            length.ok_or_else(invalid)?
        };
        if size > limit - bytes.len() {
            return Err(invalid());
        }
        let start = bytes.len();
        bytes.resize(start + size, 0);
        reader.read_exact(&mut bytes[start..])?;
        if !chunked {
            break;
        }
        let mut end = [0; 2];
        reader.read_exact(&mut end)?;
        if end != *b"\r\n" {
            return Err(invalid());
        }
        if size == 0 {
            break;
        }
    }
    Ok((status, bytes))
}

#[test]
fn bounds_apply_before_allocating_or_reading_http_bodies() {
    for head in [
        "Content-Length: 99999999\r\n\r\n",
        "Transfer-Encoding: chunked\r\n\r\n2\r\nab\r\n2\r\ncd\r\n0\r\n\r\n",
        "Content-Length: 1\r\nContent-Length: 2\r\n\r\nab",
    ] {
        assert!(response(format!("HTTP/1.1 200 OK\r\n{head}").as_bytes(), 3).is_err());
    }
    assert_eq!(
        response(
            &b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nab\r\n1\r\nc\r\n0\r\n\r\n"
                [..],
            3
        )
        .unwrap()
        .1,
        b"abc"
    );
}
