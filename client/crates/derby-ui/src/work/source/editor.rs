use super::*;
use crate::model::Action;
use crate::work::panel::timestamp;
use rune_kit_core::{CodeEditor, Dialog};
use sha2::{Digest, Sha256};

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Patch {
    pub project_id: String,
    pub path: String,
    pub original_sha256: String,
    pub new_text: String,
    pub idempotency_key: String,
}

#[derive(Clone, Debug)]
pub struct PatchResult {
    pub path: String,
    pub sha256: String,
    pub size_bytes: u64,
    pub updated_at: DateTime<Utc>,
    pub idempotency_replayed: bool,
    pub audit_record_id: Option<String>,
}

#[derive(Clone, Debug)]
pub enum PatchError {
    StaleContent,
    InvalidRequest,
    InvalidIdempotencyKey,
    IdempotencyKeyConflict,
    NotFound,
    RequestTooLarge,
    ContentTooLarge,
    PathNotAllowed,
    ServiceUnavailable,
    ExecutionUncertain,
}

impl PatchError {
    fn reason(&self) -> &'static str {
        match self {
            Self::StaleContent => "This file changed since you opened it.",
            Self::InvalidRequest => "Invalid request. Check the draft for unsupported characters.",
            Self::InvalidIdempotencyKey => "Invalid save key. Edit the draft before saving again.",
            Self::IdempotencyKeyConflict => {
                "Save key conflict. This key belongs to a different edit."
            }
            Self::NotFound => "File not found. Check the path before retrying.",
            Self::RequestTooLarge => "Request too large. Shorten the draft before saving.",
            Self::ContentTooLarge => "Content too large. Reduce the file size before saving.",
            Self::PathNotAllowed => "Path not allowed. This file cannot be replaced.",
            Self::ServiceUnavailable => "Service unavailable. Try again in a moment.",
            Self::ExecutionUncertain => "Save not confirmed. Retry to check the same save.",
        }
    }
}

#[derive(Clone, Debug)]
pub(crate) enum Confirm {
    Back,
    Leave(Action),
    Menu(String, String),
    Tab(Tab),
    Worktree(Option<String>, String),
    Reload,
    Replace,
}

#[derive(Clone, Debug)]
pub struct Editor {
    pub baseline: SourceRead,
    pub draft: TextEdit,
    pub latest: Option<Result<SourceRead, ReadError>>,
    pub error: Option<PatchError>,
    saved: Option<&'static str>,
    confirm: Option<Confirm>,
    pub(crate) expanded: bool,
    pub(crate) attempt: Option<Patch>,
    pub(crate) saving: bool,
    pub(crate) refreshing: bool,
}

impl SourceRead {
    pub(super) fn editable(&self) -> bool {
        !self.truncated && self.media_type.starts_with("text/")
    }
    fn metadata(&self) -> String {
        let mut meta = format!(
            "{}  ·  SHA {:.12}",
            crate::format_size(self.size_bytes),
            self.sha256
        );
        if let Some(time) = self.updated_at {
            meta.push_str(&format!("  ·  {}", timestamp(time)));
        }
        meta
    }
}

impl Editor {
    pub(crate) fn new(baseline: SourceRead, line: Option<usize>) -> Self {
        let mut draft = TextEdit::new(&baseline.preview_text);
        let start = line
            .and_then(|line| line.checked_sub(2))
            .and_then(|n| baseline.preview_text.match_indices('\n').nth(n))
            .map_or(0, |(i, _)| i + 1);
        draft.focus = start;
        draft.anchor = start;
        Self {
            baseline,
            draft,
            latest: None,
            error: None,
            saved: None,
            confirm: None,
            expanded: false,
            attempt: None,
            saving: false,
            refreshing: false,
        }
    }
    pub fn dirty(&self) -> bool {
        self.draft.text != self.baseline.preview_text
    }
    pub fn can_save(&self) -> bool {
        self.dirty()
            && self.baseline.editable()
            && self.latest.is_none()
            && !self.saving
            && !self.refreshing
    }
    fn confirm(&mut self, choice: Confirm, tx: &mut Tx) {
        self.confirm = Some(choice);
        tx.focus_when_shown("cancel-source", true);
    }
    fn request(&mut self, project_id: &str, replace: bool, key: String) -> Option<Patch> {
        if !self.dirty() || !self.baseline.editable() || self.saving || self.refreshing {
            return None;
        }
        let original = match (&self.latest, replace) {
            (None, false) => &self.baseline,
            (Some(Ok(file)), true) if file.editable() => file,
            _ => return None,
        };
        if let Some(previous) = &self.attempt
            && previous.original_sha256 == original.sha256
            && previous.new_text == self.draft.text
        {
            return Some(previous.clone());
        }
        let patch = Patch {
            project_id: project_id.into(),
            path: self.baseline.path.clone(),
            original_sha256: original.sha256.clone(),
            new_text: self.draft.text.clone(),
            idempotency_key: key,
        };
        self.attempt = Some(patch.clone());
        Some(patch)
    }
}

impl Source {
    pub(super) fn request_back(&mut self, tx: &mut Tx) {
        if let Some(editor) = self.editor.as_mut().filter(|e| e.dirty()) {
            editor.confirm(Confirm::Back, tx);
        } else {
            self.back(tx);
        }
    }
    fn refresh(&mut self) {
        if let Some(editor) = &mut self.editor {
            if self.live {
                editor.latest = None;
                editor.refreshing = true;
                return;
            }
            editor.latest = Some(
                self.files
                    .get(&editor.baseline.path)
                    .cloned()
                    .ok_or_else(|| ReadError::NotFound("Could not refresh this file.".into())),
            );
            editor.expanded = true;
        }
    }
    pub(crate) fn save(&mut self, project_id: &str, replace: bool, now: i64) {
        if self.live {
            if let Some(editor) = &mut self.editor {
                let Ok(random) = getrandom::u64()
                    .and_then(|a| getrandom::u64().map(|b| format!("{a:016x}{b:016x}")))
                else {
                    editor.error = Some(PatchError::ServiceUnavailable);
                    return;
                };
                if editor
                    .request(project_id, replace, format!("source-{random}"))
                    .is_some()
                {
                    editor.saving = true;
                    editor.error = None;
                }
            }
            return;
        }
        let key = format!(
            "source-{now}-{}-{:x}",
            self.patches.len(),
            Sha256::digest(project_id)
        );
        let Some(editor) = &mut self.editor else {
            return;
        };
        let Some(patch) = editor.request(project_id, replace, key) else {
            return;
        };
        self.patches.push(patch.clone());
        let result = self.responses.pop_front().unwrap_or_else(|| {
            let file = self.files.get(&patch.path).ok_or(PatchError::NotFound)?;
            if file.sha256 != patch.original_sha256 {
                return Err(PatchError::StaleContent);
            }
            if patch.new_text.contains('\0') {
                return Err(PatchError::InvalidRequest);
            }
            Ok(PatchResult {
                path: patch.path.clone(),
                sha256: format!("{:x}", Sha256::digest(patch.new_text.as_bytes())),
                size_bytes: patch.new_text.len() as u64,
                updated_at: DateTime::from_timestamp_millis(now).unwrap_or_default(),
                idempotency_replayed: false,
                audit_record_id: None,
            })
        });
        self.complete(patch, result);
    }
    pub(crate) fn complete(&mut self, patch: Patch, result: Result<PatchResult, PatchError>) {
        let Some(editor) = &mut self.editor else {
            return;
        };
        editor.saving = false;
        match result {
            Ok(result) => {
                editor.baseline.preview_text = patch.new_text;
                editor.baseline.sha256 = result.sha256;
                editor.baseline.size_bytes = result.size_bytes;
                editor.baseline.updated_at = Some(result.updated_at);
                editor.baseline.line_count =
                    Some(editor.baseline.preview_text.lines().count() as u64);
                editor.saved = Some(if result.idempotency_replayed {
                    "Already saved"
                } else {
                    "Saved"
                });
                editor.attempt = None;
                editor.latest = None;
                editor.error = None;
                if self.live {
                    return;
                }
                self.files
                    .insert(result.path.clone(), editor.baseline.clone());
                let parent = result.path.rsplit_once('/').map_or("", |p| p.0);
                if let Some(pages) = self.directories.get_mut(parent)
                    && let Some(entry) = pages
                        .items
                        .iter_mut()
                        .chain(
                            pages
                                .responses
                                .values_mut()
                                .flat_map(|page| &mut page.items),
                        )
                        .find(|entry| entry.path == result.path)
                {
                    entry.size_bytes = Some(result.size_bytes);
                    entry.modified_at = Some(result.updated_at);
                }
                if self.results.is_some() {
                    self.search();
                }
            }
            Err(PatchError::StaleContent) => {
                editor.error = None;
                editor.attempt = None;
                self.refresh();
            }
            Err(error) => editor.error = Some(error),
        }
    }
}

fn save(s: &mut State, replace: bool, tx: &mut Tx) {
    if let Some(project) = s.model.work_project() {
        let id = project.id.clone();
        if let Some(source) = current(s) {
            source.save(&id, replace, tx.unix_ms());
        }
    }
}

pub(crate) fn guard(s: &mut State, choice: Confirm, tx: &mut Tx) -> bool {
    if let Some(editor) = current(s)
        .and_then(|source| source.editor.as_mut())
        .filter(|e| e.dirty())
    {
        editor.confirm(choice, tx);
        s.drawer = false;
        true
    } else {
        false
    }
}

fn cancel(s: &mut State) {
    if let Some(editor) = current(s).and_then(|source| source.editor.as_mut()) {
        editor.confirm = None;
    }
}

fn confirm(s: &mut State, frame: Frame, tx: &mut Tx) {
    let Some(source) = current(s) else { return };
    let Some(editor) = &mut source.editor else {
        return;
    };
    let Some(choice) = editor.confirm.take() else {
        return;
    };
    if source.live && !matches!(choice, Confirm::Replace | Confirm::Reload) {
        source.selected = None;
    }
    match choice {
        Confirm::Replace => save(s, true, tx),
        Confirm::Reload => {
            if let Some(Ok(latest)) = editor.latest.take() {
                *editor = Editor::new(latest, None);
            }
        }
        Confirm::Back => source.back(tx),
        Confirm::Tab(tab) => {
            source.editor = None;
            s.model.work_mut().unwrap().tab = tab;
            tx.focus_when_shown(tab.key(), true);
            tx.scroll_into_view(tab.key());
        }
        Confirm::Worktree(target, key) => {
            source.editor = None;
            if let Some(work) = s.model.work_mut() {
                work.select_worktree(target);
            }
            tx.focus_when_shown(key, true);
        }
        Confirm::Leave(action) => {
            source.editor = None;
            s.perform(frame, action, tx);
        }
        Confirm::Menu(id, anchor) => {
            source.editor = None;
            crate::menu::open_row(s, &id, anchor, tx);
        }
    }
}

pub(crate) fn confirmation(s: &State, frame: Frame, layer: &mut Vec<El>) {
    let Some(choice) = s
        .model
        .work_project()
        .and_then(|p| p.work.source.editor.as_ref())
        .and_then(|editor| editor.confirm.as_ref())
    else {
        return;
    };
    let (title, label) = match choice {
        Confirm::Replace => ("Replace the latest text with your draft?", "Replace latest"),
        Confirm::Reload => ("Discard your draft and reload?", "Reload latest"),
        _ => ("Discard unsaved changes?", "Discard"),
    };
    let k = frame.k;
    Dialog::new("source-confirm", title)
        .width(416.0f32.min(frame.width - 24.0))
        .fit()
        .open(true)
        .on_close_tx(|s: &mut State, _| cancel(s))
        .child(
            row()
                .gap(8.0)
                .px(16.0)
                .pb(16.0)
                .child(
                    Button::new("Cancel")
                        .variant(ButtonVariant::Ghost)
                        .on_press(cancel)
                        .build(k)
                        .key("cancel-source")
                        .press_on_return(),
                )
                .child(
                    Button::new(label)
                        .variant(ButtonVariant::Ghost)
                        .on_press(move |s: &mut State, tx: &mut Tx| confirm(s, frame, tx))
                        .build(k)
                        .key("confirm-source")
                        .press_on_return(),
                ),
        )
        .build(k, layer);
}

impl Browser {
    fn stale(&self, editor: &Editor, latest: &Result<SourceRead, ReadError>) -> El {
        let k = self.frame.k;
        let mut banner = col()
            .w_full()
            .gap(6.0)
            .padding(12.0)
            .fill(self.style.stale)
            .child(
                text(PatchError::StaleContent.reason())
                    .font(k.ty.ui_medium)
                    .color(k.c.text_base)
                    .role("alert")
                    .wrap(),
            );
        let file = match latest {
            Err(error) => return banner.child(self.failure(error, |source, _| source.refresh())),
            Ok(file) => file,
        };
        banner = banner.child(
            text(format!("Latest  ·  {}", file.metadata()))
                .font(self.style.code)
                .color(k.c.text_base)
                .wrap_anywhere(),
        );
        if editor.expanded && file.media_type.starts_with("text/") {
            banner = banner.child(self.code(file, 100.0).key("latest-text"));
        }
        let actions = if self.frame.compact() { col() } else { row() };
        let mut actions = actions
            .w_full()
            .gap(4.0)
            .child(self.action("reload-latest", "Reload latest", |source, tx| {
                if let Some(editor) = &mut source.editor {
                    editor.confirm(Confirm::Reload, tx);
                }
            }))
            .child(self.action(
                "keep-editing",
                if editor.expanded {
                    "Keep editing"
                } else {
                    "Show latest"
                },
                |source, tx| {
                    if let Some(editor) = &mut source.editor {
                        editor.expanded = !editor.expanded;
                        if !editor.expanded {
                            tx.focus_when_shown_in("editor", "input", true);
                        }
                    }
                },
            ));
        if editor.expanded && file.editable() {
            actions = actions.child(
                self.action("save-latest", "Save onto latest", |source, tx| {
                    if let Some(editor) = &mut source.editor {
                        editor.confirm(Confirm::Replace, tx);
                    }
                })
                .disabled(!editor.dirty()),
            );
        }
        if !editor.expanded || !file.editable() {
            banner = banner.child(
                self.note("Save blocked. Reload or review the latest text first.")
                    .color(k.c.text_base),
            );
        }
        banner.child(actions)
    }
    fn code(&self, file: &SourceRead, height: f32) -> El {
        CodeView::new(&file.preview_text)
            .language_opt(lang_for_path(&file.path).map(str::to_owned))
            .style(self.style.code)
            .height(height)
            .width(None)
            .build(&self.style.editor_kit(self.frame.k))
    }
    pub(super) fn editor(&self, editor: &Editor) -> El {
        let k = self.frame.k;
        let file = &editor.baseline;
        let mut body = col().w_full().gap(8.0);
        let height = (self.frame.height - 286.0).max(148.0);
        if !file.editable() {
            let notice = if file.truncated {
                "Truncated preview · Read only"
            } else {
                "Binary file · Read only"
            };
            body = body
                .child(self.note(notice).color(self.style.read_only))
                .child(
                    self.note(&format!("{}  ·  {}", file.media_type, file.metadata()))
                        .font(self.style.code),
                );
            if file.media_type.starts_with("text/") {
                body = body.child(self.code(file, height));
            }
            return body;
        }
        let mut height = height;
        if editor.refreshing {
            body = body.child(self.note("File changed. Loading latest…").role("alert"));
        }
        if let Some(latest) = &editor.latest
            && !editor.saving
        {
            body = body.child(self.stale(editor, latest));
            height = (height
                - if editor.expanded {
                    if self.frame.compact() { 372.0 } else { 234.0 }
                } else {
                    140.0
                })
            .max(148.0);
        }
        if let Some(error) = &editor.error {
            body = body.child(self.note(error.reason()).color(k.c.danger.fg).role("alert"));
        }
        let (label, color) = if editor.saving {
            ("Saving…", self.style.dirty)
        } else if editor.dirty() {
            ("Unsaved changes", self.style.dirty)
        } else if let Some(saved) = editor.saved {
            (saved, self.style.saved)
        } else {
            ("", k.c.text_base)
        };
        let enabled = editor.can_save();
        let save_label = if editor.error.is_some() && enabled {
            "Retry"
        } else {
            "Save"
        };
        let save_button = row()
            .key("save")
            .role("button")
            .label(save_label)
            .focusable(enabled)
            .press_on_return()
            .disabled(!enabled)
            .focus_ring(1.0, 1.0, k.c.bg_accent)
            .center()
            .h(self.frame.layout.target(30.0))
            .px(16.0)
            .radius(k.radius.md)
            .fill(if enabled {
                derby_theme::yellow()
            } else {
                k.c.layer_01
            })
            .child(text(save_label).font(k.ty.ui_medium).color(if enabled {
                derby_theme::on_yellow()
            } else {
                k.c.text_muted
            }))
            .on_press(|s: &mut State, tx: &mut Tx| save(s, false, tx));
        let field = CodeEditor::new(&editor.draft)
            .reveal_caret_on_focus(true)
            .width(None)
            .height(height)
            .label("File contents")
            .style(self.style.code)
            .language_opt(lang_for_path(&file.path).map(str::to_owned))
            .on_edit_opt(|s: &mut State| Some(&mut current(s)?.editor.as_mut()?.draft))
            .on_change(|s: &mut State, _| {
                if let Some(editor) = current(s).and_then(|source| source.editor.as_mut()) {
                    editor.saved = None;
                    editor.error = None;
                }
            })
            .build(&self.style.editor_kit(k))
            .key("editor");
        body.child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(self.note(label).role("status").color(color).grow(1.0))
                .child(save_button),
        )
        .child(field)
        .child(self.note(&file.metadata()).font(self.style.code))
    }
}
