use crate::{State, live::PickedFile};
use derby_link::UploadFile;
use derby_state::submission::upload;
use rune::{ClipboardContent, FileDialogOptions, FileHandle, Tx};
use wasm_bindgen::{JsCast, JsValue};

// Stay below Rune's truncated paste list. The resolver applies poo's tighter
// aggregate image budget, not the storage service's 25 MiB per blob.
const MAX_FILES: usize = 10;
const MAX_BYTES: u64 = 5 << 20;
const TYPES: &[&str] = &["image/png", "image/jpeg", "image/webp", "image/gif"];

pub(crate) enum Refusal {
    Unreadable,
    Empty,
    Failed,
    FileTooLarge,
    TooMany,
    TooLarge,
}

impl Refusal {
    pub fn message(&self) -> &'static str {
        match self {
            Self::Unreadable => "Choose a readable file, not a folder.",
            Self::Empty => "Empty file. Choose a non-empty file.",
            Self::Failed => "File upload failed. Try attaching the file again.",
            Self::FileTooLarge => "File too large. Choose a file up to 25 MiB.",
            Self::TooMany => "Choose at most 10 files at once and 10 images per message.",
            Self::TooLarge => "Images are too large. Choose up to 5 MiB total per message.",
        }
    }
}

pub(super) fn pick(tx: &mut Tx, id: String) {
    let options = FileDialogOptions::default();
    tx.pick_files(options, move |s: &mut State, result, _| match result {
        Ok(Some(files)) => attach(s, &id, &files),
        Ok(None) => {}
        Err(_) => s.model.notice = Some("Cannot open file picker".into()),
    });
}

pub(super) fn attach(s: &mut State, id: &str, files: &[FileHandle]) {
    select(s, id, files.iter().map(FileHandle::js_file), "");
}

pub(super) fn share(s: &mut State, id: &str) {
    let files = std::mem::take(&mut s.shared_files);
    select(s, id, files.into_iter().map(Some), "");
}

pub(super) fn paste(s: &mut State, id: &str, content: &ClipboardContent) -> bool {
    // Rune also offers the first raster file as image(). Take only the
    // original files, never a second decoded or transcoded representation.
    if content.web_files().is_empty() {
        return false;
    }
    select(
        s,
        id,
        content.web_files().iter().map(|f| f.js_file()),
        content.text(),
    );
    true
}

fn select(s: &mut State, id: &str, handles: impl Iterator<Item = Option<JsValue>>, fallback: &str) {
    if s.model.selected().is_none_or(|session| session.id != id) {
        return;
    }
    let Some(draft) = s.model.draft_mut(id).filter(|d| d.editable()) else {
        return;
    };
    let count = draft.attachments.len();
    let bytes = draft.attachments.iter().map(|a| a.size_bytes).sum();
    let (images, files) = match validate(handles, count, bytes) {
        Ok(batch) => batch,
        Err(reason) => {
            draft.attachment_refusal = Some(reason);
            if !fallback.is_empty() {
                draft.edit.insert(fallback);
                s.model.edit();
            }
            return;
        }
    };
    draft.attachment_refusal = None;
    draft.pending_files += files.len();
    s.model.attach(id.into(), images);
    if files.is_empty() {
        return;
    }
    let host = s.model.web_host().unwrap();
    let handle = host.handle.clone();
    let id = id.to_owned();
    let fallback = fallback.to_owned();
    host.transfer
        .pasted_files(id.clone(), files, move |results| {
            handle.update(move |s, _| {
                let Some(draft) = s.model.draft_mut(&id).filter(|d| d.editable()) else {
                    return;
                };
                draft.pending_files -= results.len();
                // A selection made during the transfer must not be replaced by its reply.
                draft.edit.set_caret(draft.edit.focus);
                if results.iter().any(Result::is_err) {
                    draft.attachment_refusal = Some(Refusal::Failed);
                    if !fallback.is_empty() {
                        draft.edit.insert(&fallback);
                    }
                }
                for path in results.into_iter().flatten() {
                    let name = path.rsplit('/').next().unwrap();
                    draft.attach_file(&format!("[{name}]"), &path);
                }
                s.model.edit_session(&id);
            });
        });
}

fn validate(
    handles: impl Iterator<Item = Option<JsValue>>,
    count: usize,
    mut bytes: u64,
) -> Result<(Vec<PickedFile>, Vec<UploadFile>), Refusal> {
    let mut files = vec![];
    let mut images: Vec<PickedFile> = vec![];
    for handle in handles {
        let file = handle
            .and_then(|v| v.dyn_into::<UploadFile>().ok())
            .ok_or(Refusal::Unreadable)?;
        let filename = file.name();
        if filename.trim().is_empty()
            || filename.len() > 255
            || filename.contains(['/', '\\'])
            || filename.chars().any(char::is_control)
        {
            return Err(Refusal::Unreadable);
        }
        let size_bytes = file.size() as u64;
        if size_bytes == 0 {
            return Err(Refusal::Empty);
        }
        let mut media_type = file.type_().to_ascii_lowercase();
        if media_type.is_empty() {
            media_type = match filename
                .rsplit_once('.')
                .map(|(_, ext)| ext.to_ascii_lowercase())
                .as_deref()
            {
                Some("jpg" | "jpeg") => "image/jpeg",
                Some("png") => "image/png",
                Some("webp") => "image/webp",
                Some("gif") => "image/gif",
                _ => "application/octet-stream",
            }
            .into();
        }
        if TYPES.contains(&media_type.as_str()) {
            let meta = upload::File {
                filename,
                media_type,
                size_bytes,
            };
            if images
                .iter()
                .any(|(m, f)| m == &meta && f.last_modified() == file.last_modified())
            {
                continue;
            }
            if count + images.len() >= MAX_FILES {
                return Err(Refusal::TooMany);
            }
            if size_bytes > MAX_BYTES.saturating_sub(bytes) {
                return Err(Refusal::TooLarge);
            }
            bytes += size_bytes;
            images.push((meta, file));
        } else if !files.contains(&file) {
            if size_bytes > 25 << 20 {
                return Err(Refusal::FileTooLarge);
            }
            files.push(file);
        }
        if files.len() + images.len() > MAX_FILES {
            return Err(Refusal::TooMany);
        }
    }
    Ok((images, files))
}
