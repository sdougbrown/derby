use super::*;
use std::cell::Cell;

#[derive(Clone, Copy, Debug, Eq, PartialEq, Ord, PartialOrd)]
pub enum Scope {
    Staged,
    Working,
}

#[derive(Clone, Debug, Eq, PartialEq, Ord, PartialOrd)]
pub struct DiffRequest {
    pub scope: Scope,
    pub path: Option<String>,
}

impl DiffRequest {
    pub(super) fn key(&self) -> String {
        let scope = match self.scope {
            Scope::Staged => "staged",
            Scope::Working => "working",
        };
        format!("diff-{scope}-{}", self.path.as_deref().unwrap_or_default())
    }

    pub(super) fn open(&self, git: &mut Git, tx: &mut Tx) {
        git.selected = Some(self.clone());
        tx.focus_when_shown("back-status", true);
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Kind {
    File,
    Hunk,
    Context,
    Add,
    Remove,
}

// Keep the original patch, including preambles, binary notices and incomplete final hunks.
#[derive(Clone, Debug)]
pub struct Diff {
    pub head_sha: String,
    pub truncated: bool,
    text: String,
    lines: Vec<(usize, Kind)>,
    width: Cell<Option<(rune::TextStyle, f32)>>,
}

impl Diff {
    pub fn new(head_sha: String, text: String, truncated: bool) -> Self {
        let mut in_hunk = false;
        let mut start = 0;
        let lines = text
            .split_inclusive('\n')
            .map(|line| {
                let kind = if line.starts_with("@@") {
                    in_hunk = true;
                    Kind::Hunk
                } else if line.starts_with("diff ") {
                    in_hunk = false;
                    Kind::File
                } else if !in_hunk && (line.starts_with("--- ") || line.starts_with("+++ ")) {
                    Kind::File
                } else if line.starts_with('+') {
                    Kind::Add
                } else if line.starts_with('-') {
                    Kind::Remove
                } else {
                    Kind::Context
                };
                let offset = start;
                start += line.len();
                (offset, kind)
            })
            .collect();
        Self {
            head_sha,
            truncated,
            text,
            lines,
            width: Cell::default(),
        }
    }

    fn line(&self, i: usize) -> &str {
        let end = self.lines.get(i + 1).map_or(self.text.len(), |l| l.0);
        self.text[self.lines[i].0..end].trim_end_matches(['\r', '\n'])
    }

    fn width(&self, font: rune::TextStyle) -> f32 {
        if let Some((measured, width)) = self.width.get()
            && measured == font
        {
            return width;
        }
        let width = self
            .text
            .lines()
            .map(|line| rune::text::measure(line, &[], font, None).0)
            .fold(0.0, f32::max);
        self.width.set(Some((font, width)));
        width
    }
}

#[test]
fn file_headers_and_literal_markers_in_truncated_hunks() {
    use Kind::*;
    let patch = "--- a/file\n+++ b/file\n@@ -1,2 +1,2 @@\n context\n--- old\n+++ new\ndiff --git a/next b/next\n--- a/next\n+++ b/next\n@@ -1 +1 @@\n-old\n+part";
    let diff = Diff::new(String::new(), patch.into(), true);
    let kinds = diff.lines.iter().map(|(_, kind)| *kind).collect::<Vec<_>>();
    assert_eq!(
        kinds,
        [
            File, File, Hunk, Context, Remove, Add, File, File, File, Hunk, Remove, Add
        ]
    );
    assert_eq!(diff.line(kinds.len() - 1), "+part");
}

impl View {
    pub(super) fn diff(&self, git: &Git, request: &DiffRequest, fetch: &crate::work::Fetch) -> El {
        let gutter = self.panel.frame.layout.gutter();
        let scope = match request.scope {
            Scope::Staged => "Staged",
            Scope::Working => "Working tree",
        };
        let mut body = col()
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .shrink()
            .gap(8.0)
            .py(8.0)
            .child(
                row()
                    .w_full()
                    .px(gutter)
                    .center_y()
                    .gap(8.0)
                    .child(self.icon_button(
                        "back-status",
                        "Back",
                        &crate::icons::ARROW_BACK,
                        |g, tx| {
                            if let Some(selected) = g.selected.take() {
                                g.diff_error = None;
                                tx.focus_when_shown(selected.key(), true);
                                tx.scroll_into_view(selected.key());
                            }
                        },
                    ))
                    .child(
                        self.code(request.path.as_deref().unwrap_or("All changes"))
                            .min_w(0.0)
                            .shrink()
                            .truncate(),
                    ),
            );
        if let Some(progress) = self.panel.progress(fetch) {
            return body.child(progress.px(gutter));
        }
        let mut info = row()
            .w_full()
            .px(gutter)
            .gap(8.0)
            .center_y()
            .child(self.panel.meta(scope));
        let unavailable = ReadError::NotFound("No diff available for this path.".into());
        let result = git
            .diff_error
            .as_ref()
            .map_or_else(|| git.diffs.get(request).ok_or(&unavailable), Err);
        let diff = match result {
            Err(error) => {
                return body
                    .child(info)
                    .child(self.failure(error, |g, _| g.diff_error = None).px(gutter));
            }
            Ok(diff) => diff.clone(),
        };
        info = info.child(self.sha(&diff.head_sha));
        if diff.truncated {
            info = info.child(self.panel.meta("Diff truncated"));
        }
        body = body.child(info).child(self.panel.rule());
        if diff.lines.is_empty() {
            return body.child(self.panel.meta("No changes in this diff").px(gutter));
        }
        let style = self.style;
        let font = style.code;
        let ink = self.panel.frame.k.c.text_base;
        let rows = col()
            .w_full()
            .min_w(diff.width(font) + 2.0 * gutter)
            .role("list")
            .label("Unified diff")
            .growth(rune::GrowthSpec::default())
            .virtual_rows(
                diff.lines.len(),
                font.line_height,
                |_: &State, i| format!("line-{i}").into(),
                move |_: &State, i| {
                    let line = text(diff.line(i))
                        .font(font)
                        .color(ink)
                        .w_full()
                        .h(font.line_height)
                        .px(gutter);
                    match diff.lines[i].1 {
                        Kind::File => line.fill(style.file_header),
                        Kind::Hunk => line.color(style.hunk_header),
                        Kind::Add => line.fill(style.addition),
                        Kind::Remove => line.fill(style.removal),
                        Kind::Context => line,
                    }
                },
            );
        body.child(
            col()
                .key("git-diff")
                .scroll_xy()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .shrink()
                .child(rows),
        )
    }
}
