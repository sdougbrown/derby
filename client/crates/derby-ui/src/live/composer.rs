use super::*;
use crate::draft::{self, Request, Upload};
use derby_link::{CallError, Ticket};
use derby_state::{
    Command,
    actions::Actions,
    submission::{self as sub, upload},
};
use derby_wire::Method;
use serde_json::json;
use std::collections::BTreeSet;
#[cfg(target_os = "ios")]
use std::io::Read as _;
#[cfg(not(target_arch = "wasm32"))]
use std::{fs, io};

#[derive(Default)]
pub(crate) struct Editor {
    pub text: String,
    pub pills: Vec<draft::SavedPill>,
    pub skills: Vec<crate::completion::Skill>,
    pub status: draft::Status,
    pub items: Vec<draft::Attachment>,
    pub disabled: Option<String>,
}

pub(super) struct Composer {
    pub actions: Actions,
    pending: Option<
        mpsc::Receiver<(
            upload::Request,
            derby_link::TransferResult<upload::Metadata>,
        )>,
    >,
    failed: BTreeSet<String>,
    stop: Option<Ticket>,
    pub notice: Option<String>,
}
fn input(id: &str, text: &str, mode: Option<draft::MessageMode>) -> Command {
    let mut params = json!({"session_id":id,"text":text});
    let method = if let Some(mode) = mode {
        params["mode"] = json!(mode);
        Method::RunMessage
    } else {
        Method::RunPrompt
    };
    Command::Request { method, params }
}
#[cfg(not(target_arch = "wasm32"))]
pub(super) fn blob(j: &Journal, id: &str) -> PathBuf {
    j.dir.join(format!("{}.blob", journal::key(id)))
}
#[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
fn stage(j: &Journal, path: PathBuf) -> io::Result<(upload::File, tempfile::NamedTempFile)> {
    let media_type = match path
        .extension()
        .and_then(|s| s.to_str())
        .unwrap_or_default()
        .to_ascii_lowercase()
        .as_str()
    {
        "jpg" | "jpeg" => "image/jpeg",
        "png" => "image/png",
        "webp" => "image/webp",
        "gif" => "image/gif",
        _ => return Err(io::ErrorKind::InvalidInput.into()),
    };
    let mut file = fs::File::open(&path)?;
    let meta = file.metadata()?;
    if !meta.is_file() || meta.len() > 32 * 1024 * 1024 {
        return Err(io::ErrorKind::InvalidInput.into());
    }
    let mut temp = tempfile::NamedTempFile::new_in(&j.dir)?;
    let size_bytes = io::copy(&mut file, &mut temp)?;
    temp.as_file().sync_all()?;
    Ok((
        upload::File {
            filename: path.file_name().unwrap().to_string_lossy().into(),
            media_type: media_type.into(),
            size_bytes,
        },
        temp,
    ))
}
#[cfg(target_os = "ios")]
fn stage(j: &Journal, picked: PickedFile) -> io::Result<(upload::File, tempfile::NamedTempFile)> {
    const LIMIT: u64 = 32 * 1024 * 1024;
    let raw_name = picked
        .filename
        .clone()
        .unwrap_or_else(|| picked.handle.name().to_owned());
    let filename = std::path::Path::new(&raw_name)
        .file_name()
        .map(|name| name.to_string_lossy().into_owned())
        .filter(|name| !name.is_empty())
        .unwrap_or_else(|| "attachment".into());
    let media_type = picked
        .media_type
        .clone()
        .or_else(|| picked.handle.mime().map(str::to_owned))
        .unwrap_or_else(|| {
            match filename
                .rsplit_once('.')
                .map(|(_, ext)| ext.to_ascii_lowercase())
                .as_deref()
            {
                Some("jpg" | "jpeg") => "image/jpeg".into(),
                Some("png") => "image/png".into(),
                Some("webp") => "image/webp".into(),
                Some("gif") => "image/gif".into(),
                _ => String::new(),
            }
        });
    (|| {
        if !matches!(
            media_type.as_str(),
            "image/jpeg" | "image/png" | "image/webp" | "image/gif"
        ) {
            return Err(io::ErrorKind::InvalidInput.into());
        }
        let reader = picked.handle.reader()?;
        let mut temp = tempfile::NamedTempFile::new_in(&j.dir)?;
        let size_bytes = io::copy(&mut reader.take(LIMIT + 1), &mut temp)?;
        if size_bytes == 0 || size_bytes > LIMIT {
            return Err(io::ErrorKind::InvalidInput.into());
        }
        temp.as_file().sync_all()?;
        Ok((
            upload::File {
                filename,
                media_type,
                size_bytes,
            },
            temp,
        ))
    })()
}
impl Composer {
    pub fn new() -> Result<Self, &'static str> {
        Ok(Self {
            actions: Actions::new().map_err(|_| "Cannot load actions")?,
            pending: None,
            failed: Default::default(),
            stop: None,
            notice: None,
        })
    }
    pub fn project(&self, s: &Store, id: &str, j: &Journal, active: bool) -> Editor {
        let mut e = Editor {
            text: j.saved().drafts.get(id).cloned().unwrap_or_default(),
            pills: j.saved().draft_pills.get(id).cloned().unwrap_or_default(),
            ..Default::default()
        };
        let Some(session) = s.session(id) else {
            e.disabled = Some("Attach to send".into());
            return e;
        };
        e.skills = session
            .skills()
            .iter()
            .map(|skill| crate::completion::Skill {
                name: skill.name.clone(),
                description: skill.description.clone(),
            })
            .collect();
        e.disabled = if !session.subscribed() {
            Some(
                if session.closed() {
                    "Session closed"
                } else {
                    "Attach to send"
                }
                .into(),
            )
        } else if !s
            .capabilities()
            .is_some_and(|c| c.input_submissions == Some(true))
        {
            Some("Submissions unavailable".into())
        } else if session.run_phase().is_some_and(|phase| phase != "active") {
            Some("Wait for the run to finish.".into())
        } else {
            self.actions
                .availability(s, id, None)
                .ok()
                .into_iter()
                .flatten()
                .find(|a| {
                    a.intent == if active { "run.steer" } else { "prompt.submit" } && !a.enabled
                })
                .map(|a| a.reason)
        };
        let submission = session.submission();
        if let Some(r) = submission.draft()
            && submission.unresolved(r.submission_id()).is_some()
        {
            e.items = r
                .uploads()
                .iter()
                .map(|u| {
                    use upload::State::*;
                    let upload = match &u.state {
                        Published | Retained => Upload::Ready {
                            blob_id: u.upload_id.clone().unwrap_or_default(),
                        },
                        NeedsReupload => Upload::NeedsReupload,
                        Refused(upload::Failure::Server { status: 415, .. }) => Upload::Unsupported,
                        Refused(_) => Upload::Failed,
                        _ if self.failed.contains(&u.local_id) => Upload::Failed,
                        _ => Upload::Uploading,
                    };
                    draft::Attachment {
                        local_id: u.local_id.clone(),
                        filename: u.file.filename.clone(),
                        size_bytes: u.file.size_bytes,
                        upload,
                    }
                })
                .collect();
        }
        use sub::Status::*;
        e.status = match submission.status() {
            Some(Ready)
                if submission.draft().and_then(sub::Record::refusal)
                    == Some(&sub::Refusal::UnsupportedAttachment) =>
            {
                draft::Status::Refused(draft::Refusal::UnsupportedAttachment)
            }
            Some(Persisting | Ready | Sending) => draft::Status::Sending,
            Some(Uncertain(u)) => draft::Status::Uncertain {
                submission_id: u.submission_id,
                resolution: match u.resolution {
                    sub::Resolution::Unconfirmed => draft::Resolution::Unconfirmed,
                    sub::Resolution::Unknown => draft::Resolution::Unknown,
                    sub::Resolution::SessionMissing => draft::Resolution::SessionMissing,
                },
            },
            Some(Refused(r)) => draft::Status::Refused(match r {
                sub::Refusal::UnsupportedAttachment => draft::Refusal::UnsupportedAttachment,
                sub::Refusal::SubmissionConflict => draft::Refusal::SubmissionConflict,
                sub::Refusal::InvalidParams => draft::Refusal::InvalidParams,
                sub::Refusal::Server { code } => draft::Refusal::Server { code },
            }),
            _ => draft::Status::Draft,
        };
        e
    }
    pub fn submit<L: Link>(
        &mut self,
        d: &mut Core<L>,
        j: &mut Journal,
        id: &str,
        req: Request,
        files: Vec<PickedFile>,
    ) -> Result<(), &'static str> {
        let record = d
            .store()
            .session(id)
            .and_then(|s| s.submission().draft())
            .filter(|r| j.saved().records.contains_key(r.submission_id()))
            .cloned();
        let existing = record.as_ref().map(|r| r.submission_id());
        #[cfg(target_arch = "wasm32")]
        let staged = files;
        #[cfg(not(target_arch = "wasm32"))]
        let staged = files
            .into_iter()
            .map(|p| stage(j, p))
            .collect::<Result<Vec<_>, _>>()
            .map_err(|_| "Choose a readable image")?;
        if let Request::Send { mode, .. } = &req {
            let intent = if mode.is_some() {
                "run.steer"
            } else {
                "prompt.submit"
            };
            if !self
                .actions
                .availability(d.store(), id, None)
                .is_ok_and(|a| a.iter().any(|a| a.intent == intent && a.enabled))
            {
                return Err("Cannot send in the current run");
            }
        }
        let discard = matches!(req, Request::Discard(_));
        let command = |s: &mut Store| -> Result<Option<Command>, sub::Unavailable> {
            use draft::AttachmentAction::*;
            let missing = sub::Unavailable::InvalidInput;
            Ok(Some(match req {
                Request::Send {
                    mode,
                    text,
                    blob_ids,
                } => {
                    let command = input(id, &text, mode);
                    if let Some(r) = &record {
                        if !r
                            .uploads()
                            .iter()
                            .filter_map(|u| u.upload_id.as_ref())
                            .eq(blob_ids.iter())
                        {
                            return Err(missing);
                        }
                        s.send_edited_draft(r.submission_id(), command)?
                    } else if blob_ids.is_empty() {
                        s.send_input(command)?
                    } else {
                        return Err(missing);
                    }
                }
                Request::Resend(sub) => s.resend_input(id, &sub)?,
                Request::Discard(sub) => s.discard_submission(id, &sub)?,
                Request::Attachment(Add) => {
                    if !s
                        .session(id)
                        .is_some_and(|session| session.caps().attachments)
                    {
                        return Err(sub::Unavailable::InvalidInput);
                    }
                    if !s
                        .capabilities()
                        .is_some_and(|c| c.attachment_refs == Some(true))
                    {
                        return Err(sub::Unavailable::AttachmentRefsUnsupported);
                    }
                    let files = staged.iter().map(|(f, _)| f.clone()).collect();
                    if let Some(sub) = existing {
                        s.edit_uploads(id, sub, None, files)?
                    } else {
                        s.draft_input(input(id, "", None), files)?
                    }
                }
                Request::Attachment(Remove(local)) => {
                    s.edit_uploads(id, existing.ok_or(missing)?, Some(&local), vec![])?
                }
                Request::Attachment(Retry(local) | Reupload(local)) => {
                    let r = record.as_ref().ok_or(missing)?;
                    let u = r
                        .uploads()
                        .iter()
                        .find(|u| u.local_id == local)
                        .ok_or(sub::Unavailable::InvalidInput)?;
                    self.failed.remove(&local);
                    if !matches!(
                        u.state,
                        upload::State::NeedsReupload | upload::State::Refused(_)
                    ) {
                        return Ok(None);
                    }
                    #[cfg(target_arch = "wasm32")]
                    let file = j
                        .blobs
                        .get(&local)
                        .cloned()
                        .ok_or(sub::Unavailable::InvalidInput)?;
                    let cmd = s.reupload(r.submission_id(), &local, u.file.clone())?;
                    let replacement = s.session(id).unwrap().submission().draft().unwrap();
                    let new =
                        &replacement.uploads()[r.uploads().iter().position(|x| x == u).unwrap()];
                    #[cfg(target_arch = "wasm32")]
                    j.blobs.insert(new.local_id.clone(), file);
                    #[cfg(not(target_arch = "wasm32"))]
                    fs::hard_link(blob(j, &local), blob(j, &new.local_id))
                        .map_err(|_| sub::Unavailable::InvalidInput)?;
                    cmd
                }
            }))
        };
        d.dispatch(|s, _| match command(s) {
            Ok(cmd) => (Ok(()), cmd.into_iter().collect()),
            Err(e) => (Err(e), vec![]),
        })
        .map_err(|_| "Not ready. Try again.")?
        .map_err(|e| match e {
            sub::Unavailable::AttachmentRefsUnsupported => "Host does not support images",
            _ => "Draft unavailable. Check the session.",
        })?;
        if discard {
            j.edit().drafts.remove(id);
            j.edit().draft_pills.remove(id);
        }
        if !staged.is_empty() {
            let r = d.store().session(id).unwrap().submission().draft().unwrap();
            for ((_, temp), u) in staged.into_iter().rev().zip(r.uploads().iter().rev()) {
                #[cfg(target_arch = "wasm32")]
                j.blobs.insert(u.local_id.clone(), temp);
                #[cfg(not(target_arch = "wasm32"))]
                temp.persist(blob(j, &u.local_id))
                    .map_err(|_| "Cannot keep image")?;
            }
        }
        Ok(())
    }
    /// Cancel the current confirmed run without closing the session.
    pub fn stop<L: Link>(&mut self, d: &mut Core<L>, id: &str) -> Result<(), String> {
        if self.stop.is_some() {
            return Ok(());
        }
        let command = d
            .dispatch(|s, _| {
                (
                    self.actions.route(s, id, None, "run.cancel", &json!({})),
                    vec![],
                )
            })
            .map_err(|_| "Not ready. Try again.".to_owned())?
            .map_err(|refusal| match refusal {
                derby_state::actions::Refusal::Disabled { reason } => reason,
                _ => "No run to stop.".into(),
            })?;
        let Some((method, params)) = command.into_request() else {
            return Err("Cannot stop the run.".into());
        };
        let ticket = d
            .request(method, params)
            .map_err(|_| "Not ready. Try again.".to_owned())?;
        self.stop = Some(ticket);
        Ok(())
    }
    pub fn complete<L: Link>(&mut self, d: &mut Core<L>) {
        if let Some(ticket) = &self.stop {
            match ticket.result.try_recv() {
                Ok(Ok(_)) | Err(mpsc::TryRecvError::Disconnected) => self.stop = None,
                Ok(Err(CallError::Server(error))) => {
                    self.stop = None;
                    self.notice = Some(format!("Could not stop the run: {}", error.message));
                }
                Ok(Err(_)) => {
                    self.stop = None;
                    self.notice = Some("Could not stop the run.".into());
                }
                Err(mpsc::TryRecvError::Empty) => {}
            }
        }
        let Some(rx) = self.pending.take() else {
            return;
        };
        match rx.try_recv() {
            Ok((req, result)) => {
                let local = req.upload().local_id.clone();
                let put = matches!(req.operation(), upload::Operation::Put(_));
                let needs_retry = !put
                    && (result.is_err()
                        || result
                            .as_ref()
                            .is_ok_and(|m| m.state == upload::Remote::Writing));
                d.upload_reply(req, result);
                if needs_retry {
                    self.failed.insert(local);
                }
            }
            Err(mpsc::TryRecvError::Empty) => self.pending = Some(rx),
            Err(_) => {}
        }
    }
    pub fn start<L: Link>(&mut self, d: &mut Core<L>, j: &Journal, t: &impl Transfer) {
        if self.pending.is_some() {
            return;
        }
        for record in j.saved().records.values() {
            let id = record.submission_id();
            let Some(r) = d
                .store()
                .session(record.session_id())
                .and_then(|s| s.submission().draft())
            else {
                continue;
            };
            if r.uploads()
                .iter()
                .any(|u| self.failed.contains(&u.local_id))
            {
                continue;
            }
            if let Some(req) = d.next_upload(id) {
                let file = matches!(req.operation(), upload::Operation::Put(_))
                    .then(|| {
                        #[cfg(target_arch = "wasm32")]
                        return j.blobs.get(&req.upload().local_id).cloned();
                        #[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
                        {
                            fs::File::open(blob(j, &req.upload().local_id)).ok()
                        }
                        #[cfg(all(not(target_arch = "wasm32"), target_os = "ios"))]
                        {
                            let path = blob(j, &req.upload().local_id);
                            fs::File::open(&path)
                                .ok()
                                .map(|file| derby_link::UploadFile { file, path })
                        }
                    })
                    .flatten();
                self.pending = Some(t.upload(req, file));
                break;
            }
        }
    }
    pub fn deadline(&self, now: Duration) -> Option<Duration> {
        self.pending
            .as_ref()
            .map(|_| now + Duration::from_millis(100))
    }
}
