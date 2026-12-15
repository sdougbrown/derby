//! Session-local editor and fixture submission boundary.
use rune::TextEdit;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "snake_case")]
pub enum MessageMode {
    #[default]
    Steer,
    FollowUp,
    Interrupt,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Request {
    /// No mode is a fresh prompt. References stay ordered, including repeats.
    Send {
        mode: Option<MessageMode>,
        text: String,
        blob_ids: Vec<String>,
    },
    Resend(String),
    Discard(String),
    Attachment(AttachmentAction),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum AttachmentAction {
    Add,
    Remove(String),
    Retry(String),
    Reupload(String),
}

pub struct Attachment {
    pub local_id: String,
    pub filename: String,
    pub size_bytes: u64,
    pub upload: Upload,
}

pub enum Upload {
    Uploading,
    Ready { blob_id: String },
    NeedsReupload,
    Failed,
    Unsupported,
}

impl Upload {
    pub(crate) fn reference(&self) -> Option<&str> {
        match self {
            Self::Ready { blob_id } if !blob_id.trim().is_empty() => Some(blob_id),
            _ => None,
        }
    }
}

pub enum Refusal {
    UnsupportedAttachment,
    SubmissionConflict,
    InvalidParams,
    Server { code: Option<String> },
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Resolution {
    Unconfirmed,
    Unknown,
    SessionMissing,
}

#[derive(Default)]
pub enum Status {
    #[default]
    Draft,
    /// The host's Persisting, Ready and Sending all lock the input.
    Sending,
    Uncertain {
        submission_id: String,
        resolution: Resolution,
    },
    Refused(Refusal),
    Accepted,
}

#[derive(Default)]
pub struct Draft {
    pub edit: TextEdit,
    pub mode: MessageMode,
    pub attachments: Vec<Attachment>,
    #[cfg(target_arch = "wasm32")]
    pub(crate) attachment_refusal: Option<crate::composer::web::Refusal>,
    status: Status,
    pub(crate) confirming: bool,
    pub(crate) disabled: Option<String>,
}

impl Draft {
    pub fn status(&self) -> &Status {
        &self.status
    }

    pub fn update(&mut self, status: Status) {
        self.confirming = false;
        if matches!(status, Status::Accepted) {
            *self = Self::default();
        } else {
            self.status = status;
        }
    }

    pub fn editable(&self) -> bool {
        matches!(self.status, Status::Draft | Status::Refused(_))
    }

    pub(crate) fn unsupported(&self) -> bool {
        matches!(self.status, Status::Refused(Refusal::UnsupportedAttachment))
    }

    pub(crate) fn ready(&self) -> bool {
        self.attachments
            .iter()
            .all(|a| !self.unsupported() && a.upload.reference().is_some())
    }

    pub fn sendable(&self) -> bool {
        self.disabled.is_none()
            && self.editable()
            && !self.edit.is_composing()
            && self.ready()
            && (!self.attachments.is_empty() || !self.edit.text.trim().is_empty())
    }

    pub(crate) fn send(&mut self, working: bool) -> Option<Request> {
        if !self.sendable() {
            return None;
        }
        self.update(Status::Sending);
        #[cfg(target_arch = "wasm32")]
        {
            self.attachment_refusal = None;
        }
        Some(Request::Send {
            mode: working.then_some(self.mode),
            text: self.edit.text.clone(),
            blob_ids: self
                .attachments
                .iter()
                .map(|a| a.upload.reference().unwrap().to_owned())
                .collect(),
        })
    }

    pub(crate) fn attachment(&mut self, action: AttachmentAction) -> Option<Request> {
        use AttachmentAction::*;
        if !self.editable() {
            return None;
        }
        match &action {
            Add => (),
            Remove(id) | Retry(id) | Reupload(id) => {
                let i = self.attachments.iter().position(|a| &a.local_id == id)?;
                let upload = &mut self.attachments[i].upload;
                match &action {
                    Remove(_) => {
                        self.attachments.remove(i);
                        if self.attachments.is_empty() && self.unsupported() {
                            self.update(Status::Draft);
                        }
                    }
                    Retry(_) if matches!(upload, Upload::Failed) => *upload = Upload::Uploading,
                    Reupload(_)
                        if matches!(upload, Upload::NeedsReupload | Upload::Ready { .. })
                            && upload.reference().is_none() =>
                    {
                        *upload = Upload::Uploading
                    }
                    _ => return None,
                }
            }
        }
        Some(Request::Attachment(action))
    }

    pub(crate) fn resolve(&mut self, id: &str, choice: Recovery) -> Option<Request> {
        let Status::Uncertain {
            submission_id,
            resolution,
        } = &self.status
        else {
            return None;
        };
        if submission_id != id {
            return None;
        }
        match choice {
            Recovery::Resend
                if *resolution == Resolution::Unknown && self.ready() && !self.confirming =>
            {
                self.update(Status::Sending);
                Some(Request::Resend(id.into()))
            }
            Recovery::Confirm if self.confirming => {
                *self = Self::default();
                Some(Request::Discard(id.into()))
            }
            Recovery::Discard | Recovery::Cancel => {
                self.confirming = matches!(choice, Recovery::Discard);
                None
            }
            _ => None,
        }
    }
}

#[derive(Clone, Copy, Debug)]
pub enum Recovery {
    Resend,
    Discard,
    Confirm,
    Cancel,
}
