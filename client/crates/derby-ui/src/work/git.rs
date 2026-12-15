//! Read-only Git results belong to the project, not its selected session.
mod diff;
use super::{ReadError, Tab, panel::Panel};
use crate::{State, model::Project};
use derby_theme::GitStyle;
pub use diff::*;
use rune::{El, Tx, col, row, text};
use rune_kit_core::{Button, ButtonVariant};
use std::collections::BTreeMap;

#[derive(Clone, Debug)]
pub struct Head {
    pub branch: String,
    pub commit_sha: String,
    pub dirty: bool,
}

#[derive(Clone, Debug)]
pub struct PathStatus {
    pub path: String,
    pub status: String,
}

#[derive(Clone, Debug)]
pub struct Status {
    pub head: Head,
    pub staged: Vec<PathStatus>,
    pub unstaged: Vec<PathStatus>,
    pub untracked: Vec<String>,
}

#[derive(Clone, Debug, Default)]
pub struct Git {
    pub status: Option<Status>,
    pub status_error: Option<ReadError>,
    pub selected: Option<DiffRequest>,
    pub diffs: BTreeMap<DiffRequest, std::rc::Rc<Diff>>,
    pub diff_error: Option<ReadError>,
}

fn current(s: &mut State) -> Option<&mut Git> {
    Some(&mut s.model.work_mut().filter(|w| w.tab == Tab::Git)?.git)
}

#[derive(Clone, Copy)]
struct View {
    panel: Panel,
    style: GitStyle,
}

pub(super) fn view(panel: Panel, project: &Project) -> El {
    let view = View {
        panel,
        style: GitStyle::new(panel.frame.k, panel.style),
    };
    let git = &project.work.git;
    let body = if let Some(request) = &git.selected {
        view.diff(git, request)
    } else {
        view.list(&project.id, "status", view.status(git))
    };
    col().w_full().min_h(0.0).grow(1.0).shrink().child(body)
}

impl View {
    fn list(&self, project: &str, key: &str, body: El) -> El {
        col()
            .key(format!("git-{project}-{key}"))
            .scroll(Default::default())
            .w_full()
            .min_h(0.0)
            .grow(1.0)
            .shrink()
            .px(self.panel.frame.layout.gutter())
            .py(12.0)
            .child(body)
    }

    fn code(&self, value: &str) -> El {
        text(value)
            .font(self.style.code)
            .color(self.panel.frame.k.c.text_base)
    }

    fn sha(&self, sha: &str) -> El {
        self.code(sha.get(..8).unwrap_or(sha))
            .color(self.style.metadata)
            .label(sha)
    }

    fn button(&self, key: &str, label: &str, f: impl Fn(&mut Git, &mut Tx) + 'static) -> El {
        Button::new(label)
            .variant(ButtonVariant::Ghost)
            .on_press(move |s: &mut State, tx: &mut Tx| {
                if let Some(git) = current(s) {
                    f(git, tx);
                }
            })
            .build(self.panel.frame.k)
            .key(key)
            .press_on_return()
    }

    fn failure(&self, error: &ReadError, retry: impl Fn(&mut Git, &mut Tx) + 'static) -> El {
        col()
            .w_full()
            .gap(8.0)
            .child(self.panel.failure(error))
            .child(self.button("retry", "Retry", retry))
    }

    fn status(&self, git: &Git) -> El {
        if let Some(error) = &git.status_error {
            return self.failure(error, |g, _| g.status_error = None);
        }
        let Some(status) = &git.status else {
            return self.panel.meta("No Git status available");
        };
        let head = &status.head;
        let marker = if head.dirty {
            self.panel.marker("Dirty", self.style.dirty)
        } else {
            self.panel.marker("Clean", self.style.clean)
        };
        let mut body = col().w_full().gap(12.0).child(
            self.panel
                .line()
                .child(
                    self.code(&head.branch)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate()
                        .label(&head.branch),
                )
                .child(self.sha(&head.commit_sha))
                .child(marker),
        );
        if !head.dirty {
            return body.child(self.panel.meta("Working tree clean"));
        }
        for (name, scope, paths) in [
            ("Staged", Scope::Staged, &status.staged),
            ("Unstaged", Scope::Working, &status.unstaged),
        ] {
            body = body.child(
                self.section(name, paths.len(), Some(scope)).children(
                    paths
                        .iter()
                        .map(|p| self.path(scope, &p.path, status_label(&p.status))),
                ),
            );
        }
        body.child(
            self.section("Untracked", status.untracked.len(), None)
                .children(
                    status
                        .untracked
                        .iter()
                        .map(|path| self.path(Scope::Working, path, "Untracked")),
                ),
        )
    }

    fn section(&self, label: &str, count: usize, scope: Option<Scope>) -> El {
        let mut header = self
            .panel
            .line()
            .child(self.panel.heading(label))
            .child(self.panel.meta(&count.to_string()).grow(1.0));
        if let Some(scope) = scope.filter(|_| count > 0) {
            let request = DiffRequest { scope, path: None };
            header = header.child(
                self.button(&request.key(), "View all changes", move |git, tx| {
                    request.open(git, tx)
                })
                .label(format!("View all {} changes", label.to_lowercase())),
            );
        }
        col().w_full().child(header).child(self.panel.rule())
    }

    fn path(&self, scope: Scope, path: &str, label: &str) -> El {
        let request = DiffRequest {
            scope,
            path: Some(path.into()),
        };
        let k = self.panel.frame.k;
        self.panel
            .line()
            .key(request.key())
            .role("button")
            .label(format!("{path}, {label}"))
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .hover_fill(k.c.hover)
            .child(self.code(path).grow(1.0).min_w(0.0).truncate())
            .child(
                text(label)
                    .font(self.panel.style.cell)
                    .color(self.style.status),
            )
            .on_press(move |s: &mut State, tx: &mut Tx| {
                if let Some(git) = current(s) {
                    request.open(git, tx);
                }
            })
    }
}

fn status_label(code: &str) -> &str {
    match code {
        "M" => "Modified",
        "A" => "Added",
        "D" => "Deleted",
        "R" => "Renamed",
        "C" => "Copied",
        "U" => "Unmerged",
        "T" => "Type changed",
        "?" | "??" => "Untracked",
        other => other,
    }
}
