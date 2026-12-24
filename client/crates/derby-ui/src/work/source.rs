//! Source paths are relative to the owning project. A blank directory is its root.
mod editor;
use super::{Pages, ReadError, Tab};
use crate::{Frame, State, model::Project};
use chrono::{DateTime, Utc};
use derby_theme::{SourceStyle, WorkStyle};
pub use editor::*;
use rune::{El, Icon, Key, KeyEvent, TextEdit, TextHighlight, Tx, col, el, icon, row, text};
use rune_kit_core::{Button, ButtonVariant, CodeView, TextInput, syntax::lang_for_path};
use std::{collections::BTreeMap, time::Duration};

#[derive(Clone, Debug)]
pub struct SourceEntry {
    pub path: String,
    pub name: String,
    pub directory: bool,
    pub size_bytes: Option<u64>,
    pub modified_at: Option<DateTime<Utc>>,
}

#[derive(Clone, Debug)]
pub struct SourceRead {
    pub path: String,
    pub preview_text: String,
    pub sha256: String,
    pub size_bytes: u64,
    pub line_count: Option<u64>,
    pub media_type: String,
    pub truncated: bool,
    pub updated_at: Option<DateTime<Utc>>,
}

#[derive(Clone, Debug)]
pub struct SearchMatch {
    pub path: String,
    pub line: usize,
    pub column: usize,
    pub text: String,
}

#[derive(Clone, Debug, Default)]
pub struct SearchResult {
    pub matches: Vec<SearchMatch>,
    pub timed_out: bool,
    pub limit_hit: bool,
}

#[derive(Clone, Debug, Default)]
pub struct Source {
    pub(crate) live: bool,
    pub regex: bool,
    pub glob: TextEdit,
    pub directory: String,
    pub directories: BTreeMap<String, Pages<SourceEntry>>,
    pub files: BTreeMap<String, SourceRead>,
    pub selected: Option<String>,
    pub query: TextEdit,
    pub results: Option<Result<SearchResult, ReadError>>,
    pub search_responses: BTreeMap<String, Result<SearchResult, ReadError>>,
    pub read_error: Option<ReadError>,
    pub editor: Option<Editor>,
    pub patches: Vec<Patch>,
    pub responses: std::collections::VecDeque<Result<PatchResult, PatchError>>,
    pub line: Option<usize>,
    pub(crate) due: Option<f64>,
    return_key: String,
}

impl Source {
    pub(crate) fn clear(&mut self) {
        self.regex = false;
        self.glob = TextEdit::default();
        self.directory.clear();
        self.directories.clear();
        self.files.clear();
        self.selected = None;
        self.query = TextEdit::default();
        self.results = None;
        self.search_responses.clear();
        self.read_error = None;
        self.editor = None;
        self.patches.clear();
        self.responses.clear();
        self.line = None;
        self.due = None;
        self.return_key.clear();
    }

    pub fn search(&mut self) {
        self.due = None;
        if self.live {
            return;
        }
        let query = &self.query.text;
        self.results = if query.is_empty() {
            None
        } else if let Some(result) = self.search_responses.remove(query) {
            Some(result)
        } else {
            // Literal, project-wide fixture search. Columns are one-based byte offsets.
            let mut result = SearchResult::default();
            'files: for file in self
                .files
                .values()
                .filter(|f| f.media_type.starts_with("text/"))
            {
                for (i, line) in file.preview_text.lines().enumerate() {
                    if let Some(offset) = line.find(query) {
                        if result.matches.len() == 100 {
                            result.limit_hit = true;
                            break 'files;
                        }
                        result.matches.push(SearchMatch {
                            path: file.path.clone(),
                            line: i + 1,
                            column: offset + 1,
                            text: line.into(),
                        });
                    }
                }
            }
            Some(Ok(result))
        };
    }

    fn enter(&mut self, path: &str, tx: &mut Tx) {
        self.directory = path.into();
        self.selected = None;
        if !self.live {
            self.directories
                .entry(path.into())
                .or_insert_with(|| Pages {
                    error: Some(ReadError::NotFound("Directory unavailable.".into())),
                    ..Default::default()
                });
        }
        tx.focus_when_shown(
            if path.is_empty() {
                "source-search"
            } else {
                "up"
            },
            true,
        );
    }

    pub fn open(&mut self, path: &str, line: Option<usize>) {
        self.selected = Some(path.to_owned());
        self.line = line;
        if self.live {
            return;
        }
        self.editor = self
            .files
            .get(path)
            .map(|file| Editor::new(file.clone(), line));
        if self.editor.is_none() {
            self.read_error = Some(ReadError::NotFound("File unavailable.".into()));
        }
    }

    fn back(&mut self, tx: &mut Tx) {
        if self.live {
            self.selected = None;
        }
        self.editor = None;
        self.read_error = None;
        let key = self.return_key.clone();
        tx.focus_when_shown(key.clone(), true);
        tx.scroll_into_view(key);
    }
}

fn debounce(s: &mut State, tx: &mut Tx) {
    if let Some(source) = current(s) {
        source.results = None;
        source.due = (!source.query.text.is_empty()).then(|| tx.clock() + 0.25);
        if source.due.is_some() {
            tx.wake_after(Duration::from_millis(250));
        }
    }
}

fn current(s: &mut State) -> Option<&mut Source> {
    Some(&mut s.model.work_mut().filter(|w| w.tab == Tab::Source)?.source)
}

pub(crate) fn poll(s: &mut State, now: f64, tx: &mut Tx) -> bool {
    let Some(source) = current(s) else {
        return false;
    };
    let Some(due) = source.due else { return false };
    if now < due {
        tx.wake_after(Duration::from_secs_f64(due - now));
        return false;
    }
    source.search();
    true
}

struct Browser {
    panel: super::panel::Panel,
    frame: Frame,
    style: SourceStyle,
}

pub(super) fn view(frame: Frame, project: &Project, work: WorkStyle) -> El {
    let source = &project.work.source;
    let browser = Browser {
        panel: super::panel::Panel { frame, style: work },
        frame,
        style: SourceStyle::new(frame.k, work),
    };
    let body = if source.editor.is_some()
        || source.read_error.is_some()
        || (source.live && source.selected.is_some())
    {
        browser.preview(source, &project.work.fetch)
    } else {
        browser.browse(source, &project.work.fetch)
    };
    col().w_full().min_h(0.0).grow(1.0).shrink().child(
        col()
            .key(format!(
                "source-{}-{}-{}",
                project.id,
                source.directory,
                source.editor.is_some()
            ))
            .scroll(Default::default())
            .w_full()
            .h_full()
            .px(frame.layout.gutter())
            .py(12.0)
            .child(body),
    )
}

impl Browser {
    fn action(&self, key: &str, label: &str, f: impl Fn(&mut Source, &mut Tx) + 'static) -> El {
        Button::new(label)
            .variant(ButtonVariant::Ghost)
            .on_press(move |s: &mut State, tx: &mut Tx| {
                if let Some(source) = current(s) {
                    f(source, tx);
                }
            })
            .build(self.frame.k)
            .key(key)
            .press_on_return()
    }

    fn icon_action(
        &self,
        key: &str,
        label: &str,
        glyph: &'static Icon,
        f: impl Fn(&mut Source, &mut Tx) + 'static,
    ) -> El {
        let k = self.frame.k;
        let side = self.frame.layout.target(32.0);
        row()
            .key(key)
            .role("button")
            .label(label)
            .description(label)
            .focusable(true)
            .press_on_return()
            .focus_ring(2.0, -1.0, k.c.bg_accent)
            .size(side, side)
            .center()
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .child(icon(glyph, 18.0).color(k.c.text_muted))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                if let Some(source) = current(s) {
                    f(source, tx);
                }
            })
    }

    fn note(&self, label: &str) -> El {
        text(label)
            .font(self.frame.k.ty.ui)
            .color(self.frame.k.c.text_muted)
            .wrap_anywhere()
    }

    fn failure(&self, error: &ReadError, retry: impl Fn(&mut Source, &mut Tx) + 'static) -> El {
        col()
            .gap(8.0)
            .child(
                self.note(&error.message())
                    .role("alert")
                    .color(self.frame.k.c.danger.fg),
            )
            .child(self.action("retry", "Retry", retry))
    }

    fn preview(&self, source: &Source, fetch: &super::Fetch) -> El {
        let k = self.frame.k;
        let mut body = col().w_full().gap(8.0).child(
            row()
                .w_full()
                .center_y()
                .gap(8.0)
                .child(self.icon_action(
                    "back-source",
                    "Back",
                    &crate::icons::ARROW_BACK,
                    Source::request_back,
                ))
                .child(
                    text(source.selected.as_deref().unwrap_or_default())
                        .font(self.style.code)
                        .color(k.c.text_base)
                        .shrink()
                        .wrap_anywhere(),
                ),
        );
        if source.editor.is_none()
            && let Some(progress) = self.panel.progress(fetch)
        {
            return body.child(progress);
        }
        if let Some(error) = &source.read_error {
            body = body.child(self.failure(error, |source, _| {
                source.read_error = None;
                if let Some(path) = source.selected.clone() {
                    source.open(&path, source.line);
                }
            }));
        } else if let Some(editor) = &source.editor {
            body = body.child(self.editor(editor));
        }
        body
    }

    fn browse(&self, source: &Source, fetch: &super::Fetch) -> El {
        let k = self.frame.k;
        let search = TextInput::new(&source.query)
            .placeholder("Search project")
            .label("Search project")
            .height(self.frame.layout.target(32.0))
            .width(None)
            .on_edit_opt(|s: &mut State| Some(&mut current(s)?.query))
            .on_change(debounce)
            .on_submit(|s: &mut State, _| {
                if let Some(source) = current(s) {
                    source.search()
                }
            })
            .build(k)
            .key("source-search")
            .grow(1.0)
            .min_w(0.0)
            .shrink();
        let mut bar = row().w_full().gap(8.0).child(search);
        if !source.query.text.is_empty() {
            bar = bar.child(self.action("clear-search", "Clear", |source, _| {
                source.query = TextEdit::default();
                source.results = None;
                source.search();
            }));
        }
        let mut body = col().w_full().gap(12.0).child(bar);
        if source.live {
            let glob = TextInput::new(&source.glob)
                .placeholder("File glob")
                .label("File glob")
                .height(self.frame.layout.target(32.))
                .width(None)
                .on_edit_opt(|s: &mut State| Some(&mut current(s)?.glob))
                .on_change(debounce)
                .build(k)
                .key("file-glob")
                .min_w(0.)
                .grow(1.)
                .shrink();
            body = body.child(
                row()
                    .w_full()
                    .gap(8.)
                    .child(self.action(
                        "search-mode",
                        if source.regex { "Regex" } else { "Literal" },
                        |source, _| {
                            source.regex = !source.regex;
                        },
                    ))
                    .child(glob),
            );
            if source.due.is_some() {
                return body;
            }
            if !source.query.text.is_empty() {
                if !source.directory.is_empty() {
                    body = body.child(self.note(&format!("Searching /{}", source.directory)));
                }
                if let Some(progress) = self.panel.progress(fetch) {
                    return body.child(progress);
                }
            }
        }
        if let Some(result) = &source.results {
            return body.child(match result {
                Ok(result) => self.matches(result, &source.query.text),
                Err(error) => self.failure(error, |source, _| source.search()),
            });
        }
        if source.due.is_some() {
            return body;
        }
        let mut crumbs = row().w_full().center_y().gap(8.0);
        if !source.directory.is_empty() {
            let parent = source
                .directory
                .rsplit_once('/')
                .map_or("", |p| p.0)
                .to_owned();
            crumbs = crumbs.child(self.icon_action(
                "up",
                "Back",
                &crate::icons::ARROW_BACK,
                move |source, tx| source.enter(&parent, tx),
            ));
        }
        crumbs = crumbs.child(
            text(format!("/{}", source.directory))
                .font(self.style.code)
                .color(k.c.text_base)
                .shrink()
                .wrap_anywhere(),
        );
        let mut list = col()
            .w_full()
            .child(crumbs)
            .child(el().w_full().h(1.0).fill(k.c.border_base));
        if let Some(progress) = self.panel.progress(fetch) {
            return body.child(list.child(progress));
        }
        let Some(pages) = source.directories.get(&source.directory) else {
            return body.child(list.child(self.note("Empty directory")));
        };
        for entry in &pages.items {
            let selected = source.selected.as_ref() == Some(&entry.path);
            let kind = if entry.directory { "Folder" } else { "File" };
            let mut line = row()
                .w_full()
                .min_h(self.style.row_height)
                .center_y()
                .gap(12.0)
                .px(8.0)
                .child(self.note(kind).w(56.0).color(if selected {
                    k.c.text_base
                } else {
                    k.c.text_muted
                }))
                .child(
                    text(&entry.name)
                        .font(self.style.code)
                        .color(k.c.text_base)
                        .grow(1.0)
                        .min_w(0.0)
                        .wrap_anywhere(),
                );
            if selected {
                line = line.fill(self.style.selected);
            }
            if let Some(size) = entry.size_bytes {
                line = line.child(self.note(&crate::format_size(size)).color(if selected {
                    k.c.text_base
                } else {
                    k.c.text_muted
                }));
            }
            list = list.child(
                self.link(line, &entry.path, entry.directory, None)
                    .label(format!("{kind}, {}", entry.name)),
            );
        }
        let token = pages.next_page_token.clone();
        let load = move |source: &mut Source, _: &mut Tx| {
            if let Some(pages) = source.directories.get_mut(&source.directory) {
                pages.load(&token);
            }
        };
        if let Some(error) = &pages.error {
            list = list.child(self.failure(error, load));
        } else if source.live && pages.next_page_token.is_some() {
            list = list.child(self.panel.request(
                "load-more",
                "Load more",
                pages.next_page_token.clone(),
            ));
        } else if pages.next_page_token.is_some() {
            list = list.child(self.action("load-more", "Load more", load));
        } else if pages.items.is_empty() {
            list = list.child(self.note("Empty directory").pt(12.0));
        }
        body.child(list.focus_group())
    }

    fn link(&self, line: El, path: &str, directory: bool, number: Option<usize>) -> El {
        let k = self.frame.k;
        let path = path.to_owned();
        let key = number.map_or_else(|| format!("entry-{path}"), |n| format!("match-{path}-{n}"));
        line.key(&key)
            .role("button")
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .hover_fill(k.c.hover)
            .on_key(|s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
                if ev.key == Key::Left
                    && let Some(source) = current(s)
                    && source.query.text.is_empty()
                    && !source.directory.is_empty()
                {
                    let parent = source
                        .directory
                        .rsplit_once('/')
                        .map_or("", |p| p.0)
                        .to_owned();
                    source.enter(&parent, tx);
                    return true;
                }
                false
            })
            .on_press(move |s: &mut State, tx: &mut Tx| {
                if let Some(source) = current(s) {
                    if directory {
                        source.enter(&path, tx);
                    } else {
                        source.return_key = key.clone();
                        source.open(&path, number);
                        if number.is_some()
                            && source
                                .editor
                                .as_ref()
                                .is_some_and(|editor| editor.baseline.editable())
                        {
                            tx.focus_when_shown_in("editor", "input", true);
                        } else {
                            tx.focus_when_shown("back-source", true);
                        }
                    }
                }
            })
    }

    fn matches(&self, result: &SearchResult, query: &str) -> El {
        let k = self.frame.k;
        let mut list = col().w_full().focus_group();
        for (show, notice) in [
            (result.timed_out, "Partial results — search timed out"),
            (result.limit_hit, "More matches exist than shown"),
        ] {
            if show {
                list = list.child(self.note(notice).color(k.c.warning.fg).pb(8.0));
            }
        }
        if result.matches.is_empty() {
            list = list.child(self.note("No matches"));
        }
        for hit in &result.matches {
            let location = format!("{}:{}:{}", hit.path, hit.line, hit.column);
            let code = text(&hit.text)
                .font(self.style.code)
                .color(k.c.text_base)
                .wrap_anywhere()
                .text_highlights(
                    hit.text
                        .match_indices(query)
                        .map(|(i, m)| TextHighlight::new(i..i + m.len(), self.style.matched))
                        .collect::<Vec<_>>(),
                );
            let item = col()
                .w_full()
                .gap(4.0)
                .py(10.0)
                .px(8.0)
                .child(self.note(&location).font(self.style.code))
                .child(code);
            list = list
                .child(
                    self.link(item, &hit.path, false, Some(hit.line))
                        .label(format!("{location}, {}", hit.text)),
                )
                .child(el().w_full().h(1.0).fill(k.c.border_base));
        }
        list
    }
}
