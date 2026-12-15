//! Read-only Git results belong to the project, not its selected session.
mod diff;
mod history;
use super::{ReadError, Tab, panel::Panel};
use crate::{State, model::Project};
use derby_theme::GitStyle;
pub use diff::*;
pub use history::*;
use rune::{El, Tx, col, icon, row, text};
use rune_kit_core::{
    Button, ButtonVariant,
    headless::{TabItem, Tabs},
};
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
    pub section: Section,
    pub status: Option<Status>,
    pub status_error: Option<ReadError>,
    pub selected: Option<DiffRequest>,
    pub diffs: BTreeMap<DiffRequest, std::rc::Rc<Diff>>,
    pub diff_error: Option<ReadError>,
    pub branches: Branches,
    pub branches_error: Option<ReadError>,
    pub log: super::Pages<LogEntry>,
    pub expanded: Option<String>,
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum Section {
    #[default]
    Status,
    Branches,
    Log,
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
    let k = panel.frame.k;
    let sections = [
        (Section::Status, "Status"),
        (Section::Branches, "Branches"),
        (Section::Log, "Log"),
    ];
    let (tabs, body) = Tabs::new("git")
        .label("Git views")
        .tablist(row().radius(k.radius.md).fill(k.c.layer_01).px(2.0).py(2.0))
        .selected(git.section as usize)
        .on_select_tx(move |s: &mut State, index, _, _| {
            if let Some(git) = current(s) {
                git.section = sections[index].0;
            }
        })
        .tabs(sections.map(|(section, label)| {
            let selected = git.section == section;
            let key = format!("git-{}", label.to_lowercase());
            let mut trigger = row()
                .key(&key)
                .center()
                .w(84.0)
                .h(panel.style.row_height)
                .focus_ring(1.0, -1.0, k.c.bg_accent)
                .radius(k.radius.md)
                .hover_fill(k.c.hover)
                .child(text(label).font(k.ty.ui_medium).color(if selected {
                    k.c.bg_accent
                } else {
                    k.c.text_base
                }));
            if selected {
                trigger = trigger.fill(k.c.bg_base);
            }
            let item = TabItem::new(key, label).trigger(trigger);
            if !selected {
                return item;
            }
            let progress = panel.progress(&project.work.fetch);
            if let Some(progress) = progress
                && (section != Section::Status || git.selected.is_none())
            {
                return item.panel(view.list(&project.id, "progress", progress));
            }
            item.panel(match section {
                Section::Status => match &git.selected {
                    Some(request) => view.diff(git, request, &project.work.fetch),
                    None => view.list(&project.id, "status", view.status(git)),
                },
                Section::Branches => view.list(&project.id, "branches", view.branches(git)),
                Section::Log => view.list(&project.id, "log", view.log(git, &project.work.fetch)),
            })
        }))
        .build_parts();
    col()
        .w_full()
        .min_h(0.0)
        .grow(1.0)
        .shrink()
        .child(
            row()
                .w_full()
                .px(panel.frame.layout.gutter())
                .pt(12.0)
                .child(tabs),
        )
        .children(body)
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

    fn icon_button(
        &self,
        key: &str,
        label: &str,
        glyph: &'static rune::Icon,
        f: impl Fn(&mut Git, &mut Tx) + 'static,
    ) -> El {
        let k = self.panel.frame.k;
        let side = self.panel.frame.layout.target(32.0);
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
                if let Some(git) = current(s) {
                    f(git, tx);
                }
            })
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
