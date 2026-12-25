//! Session-local editor and fixture submission boundary.
use rune::TextEdit;
use std::collections::BTreeMap;

#[derive(Clone, Debug, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct SavedPill {
    pub start: usize,
    pub end: usize,
    pub id: String,
    pub text: String,
}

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
    /// Text behind each pill, keyed by pill id. The editor holds only the label.
    pills: BTreeMap<String, String>,
    pub(crate) completion: crate::completion::Completion,
    #[cfg(target_arch = "wasm32")]
    pub(crate) attachment_refusal: Option<crate::composer::web::Refusal>,
    #[cfg(target_arch = "wasm32")]
    pub(crate) pending_files: usize,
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

    /// A multiline paste becomes one atomic `[Pasted N lines]` pill; single-line
    /// text returns false so the field inserts it literally.
    pub(crate) fn paste(&mut self, raw: &str) -> bool {
        let text = raw.replace("\r\n", "\n").replace('\r', "\n");
        let breaks = text.matches('\n').count();
        if breaks == 0 {
            return false;
        }
        let next = self
            .pills
            .keys()
            .filter_map(|k| k.strip_prefix("paste-")?.parse::<u64>().ok())
            .max()
            .map_or(1, |n| n + 1);
        let id = format!("paste-{next}");
        self.edit
            .insert_pill(id.clone(), &format!("[Pasted {} lines]", breaks + 1));
        self.pills.insert(id, text);
        true
    }

    pub(crate) fn attach_file(&mut self, label: &str, path: &str) {
        let next = self
            .pills
            .keys()
            .filter_map(|k| k.strip_prefix("file-")?.parse::<u64>().ok())
            .max()
            .map_or(1, |n| n + 1);
        let id = format!("file-{next}");
        self.edit.insert_pill(id.clone(), label);
        self.pills.insert(id, format!("[Pasted file: {path}]"));
    }

    pub(crate) fn saved_pills(&self) -> Vec<SavedPill> {
        self.edit
            .pills()
            .filter_map(|(range, id)| {
                let text = self
                    .pills
                    .get(id)
                    .cloned()
                    .or_else(|| self.edit.text.get(range.clone()).map(str::to_owned))?;
                Some(SavedPill {
                    start: range.start,
                    end: range.end,
                    id: id.to_owned(),
                    text,
                })
            })
            .collect()
    }

    /// Restore the editor and its pill text from the host journal.
    pub(crate) fn set_edit(&mut self, text: &str, pills: &[SavedPill]) {
        let mut edit = TextEdit::new(text);
        let mut map = BTreeMap::new();
        for pill in pills {
            let Some(label) = text.get(pill.start..pill.end) else {
                continue;
            };
            if label.is_empty()
                || label.contains('\n')
                || !text.is_char_boundary(pill.start)
                || !text.is_char_boundary(pill.end)
            {
                continue;
            }
            edit.replace_with_pill(pill.start..pill.end, pill.id.clone(), label);
            map.insert(pill.id.clone(), pill.text.clone());
        }
        let end = edit.text.len();
        edit.anchor = end;
        edit.focus = end;
        self.edit = edit;
        self.pills = map;
        self.completion = Default::default();
    }

    /// Bold the session skills the draft mentions, leaving pill spans alone.
    pub(crate) fn refresh_mentions(&mut self, skills: &[crate::completion::Skill]) {
        apply_skill_marks(&mut self.edit, skills);
    }

    /// The submitted text with every pill expanded back to what the person pasted.
    pub(crate) fn expanded_text(&self) -> String {
        let text = &self.edit.text;
        let mut out = String::with_capacity(text.len());
        let mut at = 0;
        for (range, id) in self.edit.pills() {
            if range.start < at || range.end > text.len() {
                continue;
            }
            if let Some(segment) = text.get(at..range.start) {
                out.push_str(segment);
            }
            match self.pills.get(id) {
                Some(original) => out.push_str(original),
                None => out.push_str(&text[range.clone()]),
            }
            at = range.end;
        }
        out.push_str(&text[at..]);
        out
    }

    pub(crate) fn selected_text(&self) -> String {
        self.edit
            .selected_with_pills(|id| self.pills.get(id).cloned())
    }

    pub(crate) fn ready(&self) -> bool {
        #[cfg(target_arch = "wasm32")]
        if self.pending_files > 0 {
            return false;
        }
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
            text: self.expanded_text(),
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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn paste_pills_roundtrip_through_the_journal_and_expand_for_copy() {
        let mut draft = Draft::default();
        assert!(!draft.paste("one line"));
        assert!(draft.paste("first\r\nsecond\rthird"));
        assert_eq!(draft.edit.text, "[Pasted 3 lines]");
        assert_eq!(draft.expanded_text(), "first\nsecond\nthird");
        draft.edit.set_selection(0, draft.edit.text.len());
        assert_eq!(draft.selected_text(), "first\nsecond\nthird");
        assert_eq!(draft.saved_pills().len(), 1);

        let saved = draft.saved_pills();
        let mut restored = Draft::default();
        restored.set_edit("[Pasted 3 lines]", &saved);
        assert_eq!(restored.edit.pills().count(), 1);
        assert_eq!(restored.expanded_text(), "first\nsecond\nthird");
        assert!(restored.paste("another\ntwo"));
        assert_eq!(restored.edit.text, "[Pasted 3 lines][Pasted 2 lines]");
        assert_eq!(restored.expanded_text(), "first\nsecond\nthirdanother\ntwo");
    }

    #[test]
    fn skill_marks_stay_theme_neutral_and_resolve_accent_spans_at_render_time() {
        let mut draft = Draft::default();
        assert!(draft.paste("line one\nline two"));
        draft.edit.insert(" /saddle-up");
        let skills = [crate::completion::Skill {
            name: "saddle-up".into(),
            description: "Prepare the branch.".into(),
        }];
        draft.refresh_mentions(&skills);

        let mention_start = draft.edit.text.find("/saddle-up").unwrap();
        let mention_end = mention_start + "/saddle-up".len();
        assert!(
            draft
                .edit
                .marks()
                .iter()
                .all(|m| !matches!(m.mark, rune::Mark::Color(_))),
            "persisted marks must stay theme-neutral: {:?}",
            draft.edit.marks()
        );
        assert!(draft.edit.marks().contains(&rune::MarkRange::new(
            mention_start..mention_end,
            rune::Mark::Bold
        )));

        let cobalt = derby_theme::Accent::Cobalt.color(true);
        let crimson = derby_theme::Accent::Crimson.color(false);
        assert_eq!(
            skill_highlight_spans(&draft.edit, cobalt),
            vec![rune::Span::new(mention_start, mention_end).color(cobalt)]
        );
        assert_eq!(
            skill_highlight_spans(&draft.edit, crimson),
            vec![rune::Span::new(mention_start, mention_end).color(crimson)]
        );
    }
}

#[derive(Clone, Copy, Debug)]
pub enum Recovery {
    Resend,
    Discard,
    Confirm,
    Cancel,
}

/// Apply theme-neutral bold marks to recognized skill mentions in a `TextEdit`,
/// leaving existing inline pills untouched.
pub(crate) fn apply_skill_marks(edit: &mut TextEdit, skills: &[crate::completion::Skill]) {
    let names: Vec<String> = skills
        .iter()
        .filter(|skill| !skill.name.is_empty())
        .map(|skill| skill.name.clone())
        .collect();
    let pills: Vec<(std::ops::Range<usize>, String)> = edit
        .pills()
        .map(|(range, id)| (range, id.to_owned()))
        .collect();
    let mut marks: Vec<rune::MarkRange> = pills
        .iter()
        .map(|(range, id)| rune::MarkRange::new(range.clone(), rune::Mark::Pill(id.clone())))
        .collect();
    for (start, end) in crate::mention::find(&edit.text, &names) {
        if !pills
            .iter()
            .any(|(pill, _)| pill.start < end && start < pill.end)
        {
            marks.push(rune::MarkRange::new(start..end, rune::Mark::Bold));
        }
    }
    if edit.marks() != marks.as_slice() {
        edit.set_marks(marks);
    }
}

/// Build paint-only accent color spans for recognized skill mentions in `edit`,
/// resolving the active theme color at render time without mutating or cloning
/// the `TextEdit`.
pub(crate) fn skill_highlight_spans(edit: &TextEdit, color: rune::Color) -> Vec<rune::Span> {
    edit.marks()
        .iter()
        .filter(|m| m.mark == rune::Mark::Bold)
        .map(|m| rune::Span::new(m.start, m.end).color(color))
        .collect()
}
