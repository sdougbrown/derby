//! The host persists snapshots in effect order. Only a live Request owns a
//! transfer. Taking it consumes the write permission, even if it is dropped.
use super::*;

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct File {
    pub filename: String,
    pub media_type: String,
    pub size_bytes: u64,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Upload {
    pub local_id: String,
    pub file: File,
    pub upload_id: Option<String>,
    pub state: State,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum State {
    Local,
    RecoverReservation,
    VerifyReservation,
    Reserved,
    Checking,
    Writing,
    Published,
    Retained,
    NeedsReupload,
    Refused(Failure),
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Failure {
    Interrupted,
    NotImplementedOnWeb,
    Server { status: u16, code: String },
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Remote {
    Reserved,
    Writing,
    Published,
    Retained,
    WriteFailed,
    Expired,
}

#[derive(Clone, Debug, Deserialize)]
pub struct Metadata {
    pub id: String,
    pub state: Remote,
    pub size_bytes: u64,
    pub media_type: String,
    pub media_id: Option<String>,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Operation {
    Reserve,
    Put(String),
    Status(String),
}

#[derive(Debug)]
pub struct Request {
    token: Arc<()>,
    submission_id: String,
    upload: Upload,
    operation: Operation,
}

impl Request {
    pub fn operation(&self) -> &Operation {
        &self.operation
    }
    pub fn upload(&self) -> &Upload {
        &self.upload
    }
}

pub(super) fn random_id() -> Result<String, Unavailable> {
    let mut entropy = [0; 16];
    getrandom::fill(&mut entropy).map_err(|_| Unavailable::Entropy)?;
    Ok(format!("{:032x}", u128::from_be_bytes(entropy)))
}

fn valid_id(id: &str) -> bool {
    id.strip_prefix("upl_").is_some_and(|s| {
        (16..=32).contains(&s.len())
            && s.bytes()
                .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
    })
}

impl Upload {
    fn local(file: File) -> Result<Self, Unavailable> {
        Ok(Self {
            local_id: random_id()?,
            file,
            upload_id: None,
            state: State::Local,
        })
    }

    fn ready(&self) -> bool {
        matches!(self.state, State::Published | State::Retained)
    }

    fn interrupt(&mut self) {
        self.state = match self.state {
            State::Local | State::RecoverReservation => State::RecoverReservation,
            State::NeedsReupload | State::Refused(_) | State::VerifyReservation => return,
            _ => State::Checking,
        };
    }

    fn resolve(&mut self, request: Request, result: Result<Metadata, Failure>) {
        let meta = match result {
            Ok(meta)
                if valid_id(&meta.id)
                    && self.upload_id.as_ref().is_none_or(|id| *id == meta.id)
                    && meta.size_bytes == self.file.size_bytes
                    && meta
                        .media_type
                        .eq_ignore_ascii_case(self.file.media_type.trim()) =>
            {
                meta
            }
            Ok(_) | Err(Failure::Interrupted | Failure::Server { status: 500.., .. }) => return,
            Err(Failure::Server { ref code, .. })
                if matches!(code.as_str(), "not_found" | "upload_expired") =>
            {
                self.state = State::NeedsReupload;
                return;
            }
            Err(Failure::Server { ref code, .. }) if code == "state_conflict" => return,
            Err(error) => {
                self.state = State::Refused(error);
                return;
            }
        };
        if request.operation == Operation::Reserve {
            self.upload_id = Some(meta.id);
            // The idempotency replay is only a snapshot. The durable record
            // predates every possible PUT when recovering a lost reserve.
            self.state = if request.upload.state == State::Local && meta.state == Remote::Reserved {
                State::Reserved
            } else {
                State::VerifyReservation
            };
            return;
        }
        self.state = match meta.state {
            Remote::Published => State::Published,
            Remote::Retained => State::Retained,
            Remote::Writing => State::Writing,
            Remote::Reserved if request.upload.state == State::VerifyReservation => State::Reserved,
            Remote::Reserved | Remote::Expired | Remote::WriteFailed => State::NeedsReupload,
        };
    }
}

impl Record {
    /// Acknowledge this write, not an earlier revision of the same draft.
    pub fn persistence_id(&self) -> String {
        match self.revision {
            0 => self.submission_id.clone(),
            rev => format!("{}:{rev}", self.submission_id),
        }
    }

    pub fn uploads(&self) -> &[Upload] {
        &self.uploads
    }

    fn references(&self) -> Value {
        Value::Array(
            self.uploads
                .iter()
                .map(|u| json!({"blob_id":u.upload_id}))
                .collect(),
        )
    }

    pub(super) fn valid_uploads(&self) -> bool {
        let items = &self.params["attachments"];
        if self.uploads.is_empty() {
            return !self.draft && self.refusal.is_none();
        }
        self.uploads.iter().all(|u| {
            u.local_id.len() == 32
                && u.local_id.bytes().all(|b| b.is_ascii_hexdigit())
                && u.upload_id.as_deref().is_none_or(valid_id)
                && (u.upload_id.is_some()
                    || matches!(
                        u.state,
                        State::Local
                            | State::RecoverReservation
                            | State::Refused(_)
                            | State::NeedsReupload
                    ))
        }) && if self.draft && self.refusal.is_none() {
            items.is_null()
        } else {
            self.uploads.iter().all(|u| u.upload_id.is_some()) && *items == self.references()
        }
    }

    pub(super) fn reconcile_uploads(&mut self) {
        for upload in &mut self.uploads {
            upload.interrupt();
        }
    }

    pub(super) fn check_uploads(
        &self,
        caps: Option<&poo::Capabilities>,
    ) -> Result<(), Unavailable> {
        if let Some(reason) = &self.refusal {
            return Err(Unavailable::Refused(reason.clone()));
        }
        if self.uploads.is_empty() {
            return if self.params["attachments"]
                .as_array()
                .is_some_and(|a| !a.is_empty())
            {
                Err(Unavailable::AttachmentsNotReady)
            } else {
                Ok(())
            };
        }
        if caps.and_then(|c| c.attachment_refs) != Some(true) {
            return Err(Unavailable::AttachmentRefsUnsupported);
        }
        for upload in &self.uploads {
            if let State::Refused(error) = &upload.state {
                return Err(Unavailable::UploadRefused(error.clone()));
            }
            if !upload.ready() {
                return Err(Unavailable::AttachmentsNotReady);
            }
        }
        Ok(())
    }
}

impl Entry {
    pub(super) fn persist_draft(&mut self) -> Command {
        self.lifecycle = Lifecycle::Draft { persisting: true };
        self.record.draft = true;
        self.record.revision += 1;
        Command::SubmissionEffect(Effect::PersistSubmission(self.record.clone()))
    }
}

impl Store {
    /// Select files without reading them. Bind local IDs to file handles in the host, never to paths in the wire input.
    pub fn draft_input(
        &mut self,
        command: Command,
        files: Vec<File>,
    ) -> Result<Command, Unavailable> {
        let Command::Request { method, params } = command else {
            return Err(Unavailable::InvalidInput);
        };
        let (kind, params) = input(method, params)?;
        if files.is_empty() || !params["attachments"].is_null() {
            return Err(Unavailable::InvalidInput);
        }
        let connection = self.connection.ok_or(Unavailable::NotAttached)?;
        let s = self
            .sessions
            .get_mut(params["session_id"].as_str().unwrap())
            .ok_or(Unavailable::NotAttached)?;
        let record = Record {
            submission_id: random_id()?,
            kind,
            params,
            uploads: files
                .into_iter()
                .map(Upload::local)
                .collect::<Result<_, _>>()?,
            revision: 1,
            draft: true,
            refusal: None,
        };
        s.submission
            .insert(record.clone(), Some((connection, s.confirmed_by)));
        Ok(Command::SubmissionEffect(Effect::PersistSubmission(record)))
    }

    fn upload_entry(&mut self, id: &str) -> Option<&mut Entry> {
        self.sessions
            .values_mut()
            .find_map(|s| s.submission.journal.get_mut(id))
    }

    /// The host drives at most one operation per draft. After interruption or
    /// a writing diagnostic, call again on an explicit refresh or backoff.
    pub fn next_upload(&mut self, id: &str) -> Option<Request> {
        let entry = self.upload_entry(id)?;
        if entry.transfer.upgrade().is_some()
            || !matches!(
                entry.lifecycle,
                Lifecycle::Draft { persisting: false }
                    | Lifecycle::Uncertain {
                        cause: Cause::Unknown { .. }
                    }
            )
            || entry
                .record
                .refusal
                .as_ref()
                .is_some_and(|r| *r != Refusal::UnsupportedAttachment)
        {
            return None;
        }
        let upload = entry.record.uploads.iter_mut().find(|u| !u.ready())?;
        let operation = match upload.state {
            State::Local | State::RecoverReservation => Operation::Reserve,
            State::Reserved => Operation::Put(upload.upload_id.clone()?),
            State::Checking | State::Writing | State::VerifyReservation => {
                Operation::Status(upload.upload_id.clone()?)
            }
            _ => return None,
        };
        let token = Arc::new(());
        entry.transfer = Arc::downgrade(&token);
        let request = Request {
            token,
            submission_id: id.into(),
            upload: upload.clone(),
            operation,
        };
        upload.interrupt();
        Some(request)
    }

    pub fn upload_reply(
        &mut self,
        request: Request,
        result: Result<Metadata, Failure>,
    ) -> Option<Command> {
        let entry = self.upload_entry(&request.submission_id)?;
        if !entry.transfer.ptr_eq(&Arc::downgrade(&request.token)) {
            return None;
        }
        let upload = entry
            .record
            .uploads
            .iter_mut()
            .find(|u| u.local_id == request.upload.local_id)?;
        upload.resolve(request, result);
        matches!(entry.lifecycle, Lifecycle::Draft { .. }).then(|| entry.persist_draft())
    }

    pub fn reupload(
        &mut self,
        id: &str,
        local_id: &str,
        file: File,
    ) -> Result<Command, Unavailable> {
        let entry = self.upload_entry(id).ok_or(Unavailable::InvalidInput)?;
        if !matches!(entry.lifecycle, Lifecycle::Draft { persisting: false })
            || entry.transfer.upgrade().is_some()
            || entry.record.refusal.is_some()
        {
            return Err(Unavailable::Sending);
        }
        let upload = entry
            .record
            .uploads
            .iter_mut()
            .find(|u| {
                u.local_id == local_id
                    && matches!(u.state, State::NeedsReupload | State::Refused(_))
            })
            .ok_or(Unavailable::InvalidInput)?;
        *upload = Upload::local(file)?;
        Ok(entry.persist_draft())
    }

    /// Revise an unsent selection without replacing the other uploads. Removing
    /// the final file leaves a plain text draft in the host.
    pub fn edit_uploads(
        &mut self,
        session_id: &str,
        id: &str,
        remove: Option<&str>,
        add: Vec<File>,
    ) -> Result<Command, Unavailable> {
        let entry = self.upload_entry(id).ok_or(Unavailable::InvalidInput)?;
        if entry.record.session_id() != session_id
            || !matches!(entry.lifecycle, Lifecycle::Draft { persisting: false })
        {
            return Err(Unavailable::Sending);
        }
        let mut uploads = entry.record.uploads.clone();
        if let Some(local) = remove {
            let i = uploads
                .iter()
                .position(|u| u.local_id == local)
                .ok_or(Unavailable::InvalidInput)?;
            uploads.remove(i);
        }
        if uploads.is_empty() && add.is_empty() {
            return self.discard_submission(session_id, id);
        }
        for file in add {
            uploads.push(Upload::local(file)?)
        }
        entry.record.uploads = uploads;
        entry.record.refusal = None;
        entry
            .record
            .params
            .as_object_mut()
            .unwrap()
            .remove("attachments");
        Ok(entry.persist_draft())
    }

    /// Bind the current editor text and prompt/message mode at send time.
    pub fn send_edited_draft(
        &mut self,
        id: &str,
        command: Command,
    ) -> Result<Command, Unavailable> {
        let Command::Request { method, params } = command else {
            return Err(Unavailable::InvalidInput);
        };
        let (kind, params) = input(method, params)?;
        let session = params["session_id"].as_str().unwrap().to_owned();
        if !params["attachments"].is_null() {
            return Err(Unavailable::InvalidInput);
        }
        self.submit_draft(&session, id, Some((kind, params)))
    }
    pub fn send_draft(&mut self, session_id: &str, id: &str) -> Result<Command, Unavailable> {
        self.submit_draft(session_id, id, None)
    }
    fn submit_draft(
        &mut self,
        session_id: &str,
        id: &str,
        edit: Option<(InputKind, Value)>,
    ) -> Result<Command, Unavailable> {
        let connection = self.connection.ok_or(Unavailable::NotAttached)?;
        let entry = self
            .sessions
            .get(session_id)
            .and_then(|s| s.submission.journal.get(id))
            .ok_or(Unavailable::InvalidInput)?;
        if !matches!(entry.lifecycle, Lifecycle::Draft { persisting: false }) {
            return Err(Unavailable::AttachmentsNotReady);
        }
        let mut record = entry.record.clone();
        if let Some((kind, params)) = edit {
            record.kind = kind;
            record.params = params;
        }
        if record.refusal == Some(Refusal::UnsupportedAttachment) {
            record.refusal = None;
        }
        record.check_uploads(self.capabilities.as_ref())?;
        let s = self.attached_submission(session_id)?;
        record.params["attachments"] = record.references();
        record.draft = false;
        record.revision += 1;
        s.submission
            .insert(record.clone(), Some((connection, s.confirmed_by)));
        Ok(Command::SubmissionEffect(Effect::PersistSubmission(record)))
    }
}
