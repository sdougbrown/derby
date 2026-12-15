use crate::{State, live::PickedFile};
use derby_link::UploadFile;
use derby_state::submission::upload;
use rune::{ClipboardContent, FileDialogOptions, FileHandle, Tx};
use wasm_bindgen::{JsCast, JsValue};

// Stay below Rune's truncated paste list. The resolver applies poo's tighter
// aggregate image budget, not the storage service's 25 MiB per blob.
const MAX_IMAGES: usize = 10;
const MAX_BYTES: u64 = 5 << 20;
const TYPES: &[&str] = &["image/png", "image/jpeg", "image/webp", "image/gif"];

pub(crate) enum Refusal {
    Unreadable,
    Empty,
    Unsupported,
    TooMany,
    TooLarge,
}

impl Refusal {
    pub fn message(&self) -> &'static str {
        match self {
            Self::Unreadable => "Choose a readable image file, not a folder.",
            Self::Empty => "Empty file. Choose a non-empty image.",
            Self::Unsupported => "Unsupported file type. Choose PNG, JPEG, WebP or GIF.",
            Self::TooMany => "Choose at most 10 images per message.",
            Self::TooLarge => "Images are too large. Choose up to 5 MiB total per message.",
        }
    }
}

pub(super) fn pick(tx: &mut Tx, id: String) {
    let options = FileDialogOptions::default().filter("Images", TYPES);
    tx.pick_files(options, move |s: &mut State, result, _| match result {
        Ok(Some(files)) => attach(s, &id, &files),
        Ok(None) => {}
        Err(_) => s.model.notice = Some("Cannot open file picker".into()),
    });
}

pub(super) fn attach(s: &mut State, id: &str, files: &[FileHandle]) {
    select(s, id, files.iter().map(FileHandle::js_file));
}

pub(super) fn paste(s: &mut State, id: &str, content: &ClipboardContent) -> bool {
    // Rune also offers the first raster file as image(). Take only the
    // original files, never a second decoded or transcoded representation.
    if content.web_files().is_empty() {
        return false;
    }
    select(s, id, content.web_files().iter().map(|f| f.js_file()));
    true
}

fn select(s: &mut State, id: &str, handles: impl Iterator<Item = Option<JsValue>>) {
    let Some(draft) = s.model.draft_mut(id).filter(|d| d.editable()) else {
        return;
    };
    let count = draft.attachments.len();
    let bytes = draft.attachments.iter().map(|a| a.size_bytes).sum();
    match validate(handles, count, bytes) {
        Ok(files) if !files.is_empty() => {
            draft.attachment_refusal = None;
            s.model.attach(id.into(), files);
        }
        Ok(_) => {}
        Err(reason) => draft.attachment_refusal = Some(reason),
    }
}

fn validate(
    handles: impl Iterator<Item = Option<JsValue>>,
    count: usize,
    mut bytes: u64,
) -> Result<Vec<PickedFile>, Refusal> {
    let mut files: Vec<PickedFile> = vec![];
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
                _ => return Err(Refusal::Unsupported),
            }
            .into();
        }
        if !TYPES.contains(&media_type.as_str()) {
            return Err(Refusal::Unsupported);
        }
        let meta = upload::File {
            filename,
            media_type,
            size_bytes,
        };
        if files
            .iter()
            .any(|(m, f)| m == &meta && f.last_modified() == file.last_modified())
        {
            continue;
        }
        if count + files.len() >= MAX_IMAGES {
            return Err(Refusal::TooMany);
        }
        if size_bytes > MAX_BYTES.saturating_sub(bytes) {
            return Err(Refusal::TooLarge);
        }
        bytes += size_bytes;
        files.push((meta, file));
    }
    Ok(files)
}
