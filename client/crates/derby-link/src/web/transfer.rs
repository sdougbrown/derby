use super::WebLink;
use crate::{
    Transfer, TransferResult, TransferTicket, UploadFile,
    transfer::{MAX_JSON, MAX_MEDIA, decode, interrupted, metadata, validate},
    upload::{Failure, Metadata, Operation, Request},
};
use js_sys::{Reflect, Uint8Array};
use std::sync::mpsc::{self, Receiver};
use wasm_bindgen::JsCast;
use wasm_bindgen_futures::{JsFuture, spawn_local};
use web_sys::{
    AbortSignal, Headers, ReadableStreamDefaultReader, RequestCache, RequestCredentials,
    RequestInit, RequestMode, RequestRedirect, Response,
};

#[derive(Clone)]
pub struct WebTransfer(String);

impl WebLink {
    pub fn transfer(&self) -> WebTransfer {
        WebTransfer(self.origin.clone())
    }
}

fn ticket<T: 'static>(task: impl Future<Output = T> + 'static) -> Receiver<T> {
    let (tx, rx) = mpsc::channel();
    spawn_local(async move {
        let _ = tx.send(task.await);
    });
    rx
}

impl Transfer for WebTransfer {
    fn upload(
        &self,
        request: Request,
        file: Option<UploadFile>,
    ) -> Receiver<(Request, TransferResult<Metadata>)> {
        let origin = self.clone();
        ticket(async move {
            let result = origin.upload_request(&request, file).await;
            (request, result)
        })
    }

    fn status(&self, id: &str) -> TransferTicket<Metadata> {
        let (origin, id) = (self.clone(), id.to_owned());
        ticket(async move { origin.upload_status(&id).await })
    }

    fn media(&self, id: &str) -> TransferTicket<Vec<u8>> {
        self.download("media", "med_", id, MAX_MEDIA)
    }
}

impl WebTransfer {
    pub fn pasted_files(
        &self,
        session: String,
        files: Vec<UploadFile>,
        done: impl FnOnce(Vec<TransferResult<String>>) + 'static,
    ) {
        let origin = self.clone();
        spawn_local(async move {
            let mut results = Vec::new();
            for file in files {
                results.push(origin.pasted_file(&session, file).await);
            }
            done(results);
        });
    }

    async fn pasted_file(&self, session: &str, file: UploadFile) -> TransferResult<String> {
        if file.size() > MAX_MEDIA as f64 {
            return Err(Failure::Interrupted);
        }
        let route = format!(
            "pasted-files?session_id={}&filename={}",
            js_sys::encode_uri_component(session),
            js_sys::encode_uri_component(&file.name())
        );
        let init = RequestInit::new();
        let headers = Headers::new().map_err(interrupted)?;
        headers
            .set("Content-Type", "application/octet-stream")
            .map_err(interrupted)?;
        init.set_headers(&headers);
        init.set_body_opt_blob(Some(&file));
        let bytes = self.exchange("POST", &route, init, MAX_JSON).await?;
        let envelope: serde_json::Value = serde_json::from_slice(&bytes).map_err(interrupted)?;
        let path = envelope["data"]["path"]
            .as_str()
            .ok_or(Failure::Interrupted)?;
        let name = path
            .strip_prefix("attachments/")
            .ok_or(Failure::Interrupted)?;
        if name.trim_matches('.').is_empty()
            || !name
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"._-".contains(&b))
        {
            return Err(Failure::Interrupted);
        }
        Ok(path.to_owned())
    }

    pub fn artifact(&self, id: &str) -> TransferTicket<Vec<u8>> {
        self.download("artifacts", "art_", id, 50 * 1024 * 1024)
    }

    fn download(
        &self,
        route: &'static str,
        prefix: &'static str,
        id: &str,
        limit: usize,
    ) -> TransferTicket<Vec<u8>> {
        let (origin, id) = (self.clone(), id.to_owned());
        ticket(async move {
            validate(&id, prefix)?;
            origin
                .exchange("GET", &format!("{route}/{id}"), RequestInit::new(), limit)
                .await
        })
    }

    async fn upload_status(&self, id: &str) -> TransferResult<Metadata> {
        validate(id, "upl_")?;
        metadata(
            &self
                .exchange(
                    "GET",
                    &format!("uploads/{id}"),
                    RequestInit::new(),
                    MAX_JSON,
                )
                .await?,
        )
    }

    async fn upload_request(
        &self,
        request: &Request,
        file: Option<UploadFile>,
    ) -> TransferResult<Metadata> {
        let upload = request.upload();
        let init = RequestInit::new();
        let headers = Headers::new().map_err(interrupted)?;
        let (method, path) = match request.operation() {
            Operation::Status(id) => return self.upload_status(id).await,
            Operation::Reserve => {
                headers
                    .set("Idempotency-Key", &upload.local_id)
                    .map_err(interrupted)?;
                headers
                    .set("Content-Type", "application/json")
                    .map_err(interrupted)?;
                init.set_body_opt_str(Some(
                    &serde_json::to_string(&upload.file).map_err(interrupted)?,
                ));
                ("POST", "uploads".to_owned())
            }
            Operation::Put(id) => {
                validate(id, "upl_")?;
                let file = file.ok_or(Failure::Interrupted)?;
                let n = upload.file.size_bytes;
                if !(1..=MAX_MEDIA as u64).contains(&n) || file.size() != n as f64 {
                    return Err(Failure::Interrupted);
                }
                headers
                    .set("Content-Type", "application/octet-stream")
                    .map_err(interrupted)?;
                // Fetch derives Content-Length from File and streams it outside Wasm.
                init.set_body_opt_blob(Some(&file));
                ("PUT", format!("uploads/{id}"))
            }
        };
        init.set_headers(&headers);
        metadata(&self.exchange(method, &path, init, MAX_JSON).await?)
    }

    async fn exchange(
        &self,
        method: &str,
        path: &str,
        init: RequestInit,
        limit: usize,
    ) -> TransferResult<Vec<u8>> {
        let url = format!("{}/api/v1/{path}", self.0);
        init.set_method(method);
        init.set_mode(RequestMode::SameOrigin);
        init.set_credentials(RequestCredentials::SameOrigin);
        init.set_redirect(RequestRedirect::Error);
        init.set_cache(RequestCache::NoStore);
        init.set_signal(Some(&AbortSignal::timeout_with_u32(60_000)));
        let window = web_sys::window().ok_or(Failure::Interrupted)?;
        let response: Response = JsFuture::from(window.fetch_with_str_and_init(&url, &init))
            .await
            .map_err(interrupted)?
            .dyn_into()
            .map_err(interrupted)?;
        let status = response.status();
        let limit = if status == 200 { limit } else { MAX_JSON };
        // Bound decoded bytes, including compressed or chunked responses.
        let reader: ReadableStreamDefaultReader = response
            .body()
            .ok_or(Failure::Interrupted)?
            .get_reader()
            .dyn_into()
            .map_err(interrupted)?;
        let mut bytes = Vec::new();
        loop {
            let item = JsFuture::from(reader.read()).await.map_err(interrupted)?;
            if Reflect::get(&item, &"done".into())
                .map_err(interrupted)?
                .is_truthy()
            {
                return decode(method, status, bytes);
            }
            let chunk: Uint8Array = Reflect::get(&item, &"value".into())
                .map_err(interrupted)?
                .dyn_into()
                .map_err(interrupted)?;
            let start = bytes.len();
            let len = chunk.length() as usize;
            if len > limit - start {
                let _ = JsFuture::from(reader.cancel()).await;
                return Err(Failure::Interrupted);
            }
            bytes.resize(start + len, 0);
            chunk.copy_to(&mut bytes[start..]);
        }
    }
}
