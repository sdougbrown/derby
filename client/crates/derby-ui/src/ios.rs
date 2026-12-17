//! Native iOS attachment capture and scanning bridge. The Swift shell presents
//! the system picker and writes one bounded, app-owned file; Rust takes ownership
//! of that file and stages it on the upload worker. Only request IDs, paths and
//! metadata cross the ABI.
use crate::{
    State,
    live::{HostId, PickedFile},
};
use std::{
    collections::BTreeMap,
    ffi::CStr,
    os::raw::c_char,
    path::PathBuf,
    sync::{
        Mutex, OnceLock,
        atomic::{AtomicU64, Ordering},
    },
};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum SourceKind {
    Camera,
    Scanner,
}

impl SourceKind {
    const fn code(self) -> u32 {
        match self {
            Self::Camera => 2,
            Self::Scanner => 3,
        }
    }
}

unsafe extern "C" {
    fn derby_ios_attachment_source_available(kind: u32) -> bool;
    fn derby_ios_present_attachment_source(request_id: u64, kind: u32) -> bool;
}

type Wake = Box<dyn Fn() + Send + Sync>;
static WAKE: OnceLock<Wake> = OnceLock::new();
static NEXT: AtomicU64 = AtomicU64::new(1);
static PENDING: Mutex<BTreeMap<u64, (Option<HostId>, String)>> = Mutex::new(BTreeMap::new());
static RESULTS: Mutex<Vec<ResultEvent>> = Mutex::new(Vec::new());

struct ResultEvent {
    request_id: u64,
    status: i32,
    path: Option<PathBuf>,
    filename: Option<String>,
    media_type: Option<String>,
    size: u64,
}

pub(crate) fn set_wake(wake: impl Fn() + Send + Sync + 'static) {
    let _ = WAKE.set(Box::new(wake));
}

pub(crate) fn available(kind: SourceKind) -> bool {
    // SAFETY: the Swift shell exports this symbol for the app target and only
    // reads a plain enum value on the main thread.
    unsafe { derby_ios_attachment_source_available(kind.code()) }
}

pub(crate) fn request(s: &State, session: String, kind: SourceKind) -> Result<(), &'static str> {
    if !available(kind) {
        return Err("That attachment source is unavailable on this device.");
    }
    let request_id = NEXT.fetch_add(1, Ordering::Relaxed);
    let host = s.active_host().cloned();
    PENDING
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(request_id, (host, session.clone()));
    // SAFETY: called from Rune's main-thread frame with a request ID and kind.
    let presented = unsafe { derby_ios_present_attachment_source(request_id, kind.code()) };
    if !presented {
        PENDING
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remove(&request_id);
        return Err("Cannot present that attachment source.");
    }
    // Remember the session while the picker is open so a cancel keeps no draft.
    let _ = session;
    Ok(())
}

unsafe fn text(ptr: *const c_char) -> Option<String> {
    if ptr.is_null() {
        return None;
    }
    // SAFETY: Swift passes NUL-terminated UTF-8 strings for this callback.
    let value = unsafe { CStr::from_ptr(ptr) }.to_str().ok()?;
    (!value.is_empty()).then(|| value.to_owned())
}

/// Called once on the main thread by the Swift capture/scanner delegate.
///
/// # Safety
/// When `status` is zero, `path`, `filename` and `media_type` must be null or
/// valid NUL-terminated UTF-8 strings for the duration of this call.
#[allow(unsafe_code)]
#[unsafe(no_mangle)]
pub unsafe extern "C" fn derby_ios_attachment_source_finish(
    request_id: u64,
    status: i32,
    path: *const c_char,
    filename: *const c_char,
    media_type: *const c_char,
    size: u64,
) {
    let event = if status == 0 {
        // SAFETY: the pointers follow the callback contract above.
        let (path, filename, media_type) =
            unsafe { (text(path), text(filename), text(media_type)) };
        ResultEvent {
            request_id,
            status,
            path: path.map(PathBuf::from),
            filename,
            media_type,
            size,
        }
    } else {
        ResultEvent {
            request_id,
            status,
            path: None,
            filename: None,
            media_type: None,
            size: 0,
        }
    };
    RESULTS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .push(event);
    if let Some(wake) = WAKE.get() {
        wake();
    }
}

pub(crate) fn poll(s: &mut State) -> bool {
    let events = std::mem::take(&mut *RESULTS.lock().unwrap_or_else(|e| e.into_inner()));
    let mut changed = false;
    for event in events {
        let Some((host, session)) = PENDING
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remove(&event.request_id)
        else {
            continue;
        };
        let Some(model) = s.host_model_mut(host.as_ref()) else {
            if let Some(path) = event.path {
                let _ = std::fs::remove_file(path);
            }
            continue;
        };
        match event.status {
            0 => match (event.path, event.filename, event.media_type) {
                (Some(path), Some(filename), Some(media_type)) if event.size > 0 => {
                    let picked = PickedFile::captured(path, filename, media_type);
                    model.attach(session, vec![picked]);
                    changed = true;
                }
                (path, _, _) => {
                    if let Some(path) = path {
                        let _ = std::fs::remove_file(path);
                    }
                    model.notice = Some("That attachment is unavailable.".into());
                    changed = true;
                }
            },
            1 => {}
            _ => {
                model.notice = Some("Could not prepare that attachment.".into());
                changed = true;
            }
        }
    }
    changed
}
