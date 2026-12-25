//! Read-only Git results belong to the project, not its selected session.
mod diff;
mod history;
use super::{ReadError, Tab, panel::Panel};
use crate::{
    State,
    model::{Action, Project},
};
use derby_theme::GitStyle;
pub use diff::*;
pub use history::*;
use rune::{El, Tx, col, icon, row, text};
use rune_kit_core::{
    Button, ButtonVariant, TextInput,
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
pub struct NewWorktreeForm {
    pub open: bool,
    pub name: rune::TextEdit,
    pub branch: rune::TextEdit,
    pub creating: bool,
    pub error: Option<String>,
}

#[derive(Clone, Debug)]
pub struct WorktreeRemoval {
    pub worktree_id: String,
    pub delete_branch: bool,
    pub force_offer: bool,
    pub busy: bool,
    pub pending: bool,
    pub error: Option<String>,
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
    pub new_worktree: NewWorktreeForm,
    pub remove_worktree: Option<WorktreeRemoval>,
    pub worktree_notice: Option<String>,
    pub worktrees_error: Option<ReadError>,
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum Section {
    #[default]
    Status,
    Branches,
    Log,
    Worktrees,
}

impl Git {
    pub(crate) fn clear(&mut self) {
        *self = Self {
            section: self.section,
            ..Self::default()
        };
    }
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
    let mut sections = vec![
        (Section::Status, "Status"),
        (Section::Branches, "Branches"),
        (Section::Log, "Log"),
    ];
    if !project.work.worktrees.is_empty() || git.worktrees_error.is_some() {
        sections.push((Section::Worktrees, "Worktrees"));
    }
    let active = if git.section == Section::Worktrees
        && project.work.worktrees.is_empty()
        && git.worktrees_error.is_none()
    {
        Section::Status
    } else {
        git.section
    };
    let selected_index = sections
        .iter()
        .position(|(section, _)| *section == active)
        .unwrap_or(0);
    let tab_sections = sections.clone();
    let (tabs, body) = Tabs::new("git")
        .label("Git views")
        .tablist(row().radius(k.radius.md).fill(k.c.layer_01).px(2.0).py(2.0))
        .selected(selected_index)
        .on_select_tx(move |s: &mut State, index, _, _| {
            if let Some(git) = current(s) {
                git.section = tab_sections[index].0;
            }
        })
        .tabs(sections.into_iter().map(|(section, label)| {
            let selected = active == section;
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
                Section::Worktrees => view.list(&project.id, "worktrees", view.worktrees(project)),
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

    fn action_button(&self, key: &str, label: &str, action: Action) -> El {
        let k = self.panel.frame.k;
        Button::new(label)
            .variant(ButtonVariant::Ghost)
            .on_press(move |s: &mut State, _tx: &mut Tx| {
                s.model.dispatch(action.clone());
            })
            .build(k)
            .key(key)
            .press_on_return()
    }

    fn action_toggle(&self, key: &str, label: &str, active: bool, action: Action) -> El {
        let k = self.panel.frame.k;
        let c = &k.c;
        row()
            .key(key)
            .role("button")
            .label(label)
            .a11y_selected(active)
            .focusable(true)
            .press_on_return()
            .h(self.panel.frame.layout.target(28.0))
            .px(8.0)
            .center_y()
            .gap(6.0)
            .radius(k.radius.md)
            .border(1.0, if active { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
            .fill(if active {
                c.layer_01
            } else {
                rune::Color::TRANSPARENT
            })
            .child(
                text(label)
                    .font(if active { k.ty.ui_medium } else { k.ty.ui })
                    .color(if active { c.text_base } else { c.text_muted }),
            )
            .on_press(move |s: &mut State, _tx: &mut Tx| {
                s.model.dispatch(action.clone());
            })
    }

    fn worktree_form(&self, git: &Git) -> El {
        let k = self.panel.frame.k;
        let c = &k.c;
        let form = &git.new_worktree;
        let mut body = col()
            .key("worktree-new-form")
            .w_full()
            .gap(6.0)
            .px(4.0)
            .py(8.0)
            .child(
                TextInput::new(&form.name)
                    .label("Worktree name")
                    .placeholder("Worktree name (e.g. fix-cache)")
                    .width(None)
                    .height(self.panel.frame.layout.target(32.0))
                    .on_edit(|s: &mut State| &mut s.model.work_mut().unwrap().git.new_worktree.name)
                    .build(k)
                    .key("worktree-new-name"),
            )
            .child(
                TextInput::new(&form.branch)
                    .label("Branch (optional)")
                    .placeholder("Branch (optional — defaults to name)")
                    .width(None)
                    .height(self.panel.frame.layout.target(32.0))
                    .on_edit(|s: &mut State| {
                        &mut s.model.work_mut().unwrap().git.new_worktree.branch
                    })
                    .build(k)
                    .key("worktree-new-branch"),
            )
            .child(
                row()
                    .gap(8.0)
                    .center_y()
                    .child(
                        Button::new("Create")
                            .variant(ButtonVariant::Submit)
                            .disabled(form.creating)
                            .on_press(|s: &mut State, _tx: &mut Tx| {
                                s.model.dispatch(Action::WorktreeCreate);
                            })
                            .build(k)
                            .key("worktree-new-create")
                            .press_on_return(),
                    )
                    .child(self.action_button(
                        "worktree-new-cancel",
                        "Cancel",
                        Action::WorktreeCancelCreate,
                    )),
            );
        if let Some(error) = &form.error {
            body = body.child(
                text(error.as_str())
                    .key("worktree-new-error")
                    .role("alert")
                    .font(k.ty.ui)
                    .color(c.danger.fg)
                    .wrap(),
            );
        }
        body
    }

    fn worktree_removal(&self, worktree: &crate::work::Worktree, removal: &WorktreeRemoval) -> El {
        let k = self.panel.frame.k;
        let c = &k.c;
        let mut row = row()
            .gap(8.0)
            .center_y()
            .child(self.action_toggle(
                "worktree-delete-branch",
                "Delete branch",
                removal.delete_branch,
                Action::WorktreeSetDeleteBranch(!removal.delete_branch),
            ))
            .child(
                Button::new("Confirm")
                    .variant(ButtonVariant::Submit)
                    .disabled(removal.pending)
                    .on_press({
                        let worktree_id = worktree.id.clone();
                        let delete_branch = removal.delete_branch;
                        move |s: &mut State, _tx: &mut Tx| {
                            s.model.dispatch(Action::WorktreeConfirmRemove {
                                worktree_id: worktree_id.clone(),
                                force: false,
                                delete_branch,
                            });
                        }
                    })
                    .build(k)
                    .key("worktree-confirm-remove")
                    .press_on_return(),
            )
            .child(self.action_button(
                "worktree-cancel-remove",
                "Cancel",
                Action::WorktreeCancelRemove,
            ));
        if removal.force_offer && !removal.busy {
            row = row.child(
                Button::new("Force purge")
                    .variant(ButtonVariant::Danger)
                    .disabled(removal.pending)
                    .on_press({
                        let worktree_id = worktree.id.clone();
                        let delete_branch = removal.delete_branch;
                        move |s: &mut State, _tx: &mut Tx| {
                            s.model.dispatch(Action::WorktreeConfirmRemove {
                                worktree_id: worktree_id.clone(),
                                force: true,
                                delete_branch,
                            });
                        }
                    })
                    .build(k)
                    .key("worktree-force-purge")
                    .press_on_return(),
            );
        }
        let mut block = col()
            .key(format!("worktree-confirm-{}", worktree.id))
            .w_full()
            .gap(6.0)
            .px(4.0)
            .py(6.0)
            .child(
                text(format!("Remove worktree “{}”?", worktree.name))
                    .font(k.ty.ui_medium)
                    .color(c.text_base),
            )
            .child(row);
        if let Some(error) = &removal.error {
            block = block.child(
                text(error.as_str())
                    .key("worktree-remove-error")
                    .role("alert")
                    .font(k.ty.ui)
                    .color(c.danger.fg)
                    .wrap(),
            );
        }
        block
    }

    fn worktrees_error_view(&self, error: &ReadError) -> El {
        let k = self.panel.frame.k;
        col()
            .w_full()
            .gap(8.0)
            .child(
                text(error.message())
                    .key("worktrees-error")
                    .role("alert")
                    .font(k.ty.ui)
                    .color(k.c.danger.fg)
                    .wrap(),
            )
            .child(self.action_button("worktrees-retry", "Retry", Action::WorktreeRefresh))
    }

    fn worktrees(&self, project: &Project) -> El {
        let k = self.panel.frame.k;
        let work = &project.work;
        let git = &work.git;
        if work.worktrees.is_empty() {
            if let Some(error) = &git.worktrees_error {
                return self.worktrees_error_view(error);
            }
            if let Some(notice) = &git.worktree_notice {
                return col()
                    .w_full()
                    .gap(8.0)
                    .child(
                        text(notice.as_str())
                            .key("worktree-notice")
                            .role("alert")
                            .font(k.ty.ui)
                            .color(k.c.danger.fg)
                            .wrap(),
                    )
                    .child(self.panel.meta("No worktrees available"));
            }
            return self.panel.meta("No worktrees available");
        }
        let can_prune = work
            .worktrees
            .iter()
            .any(|worktree| !worktree.is_main && worktree.merged && !worktree.dirty);
        let mut header = self
            .panel
            .line()
            .child(self.panel.heading("Worktrees").grow(1.0))
            .child(self.action_button(
                "worktree-new",
                "+ New worktree",
                Action::WorktreeBeginCreate,
            ));
        if can_prune {
            header = header.child(self.action_button(
                "worktree-prune-merged",
                "Prune merged",
                Action::WorktreePruneMerged,
            ));
        }
        let mut body = col().w_full().child(header).child(self.panel.rule());
        if let Some(error) = &git.worktrees_error {
            body = body.child(self.worktrees_error_view(error));
        }
        if let Some(notice) = &git.worktree_notice {
            body = body.child(
                text(notice.as_str())
                    .key("worktree-notice")
                    .role("alert")
                    .font(k.ty.ui)
                    .color(k.c.danger.fg)
                    .wrap(),
            );
        }
        if git.new_worktree.open {
            body = body.child(self.worktree_form(git));
        }
        let mut entries: Vec<El> = Vec::new();
        for worktree in &work.worktrees {
            let selected = match work.worktree_id.as_deref() {
                None => worktree.is_main,
                Some(id) => worktree.id == id,
            };
            let is_main = worktree.is_main;
            let target = (!is_main).then(|| worktree.id.clone());
            let mut line = self
                .panel
                .line()
                .key(format!("worktree-{}", worktree.id))
                .role("button")
                .label(&worktree.name)
                .a11y_selected(selected)
                .focusable(true)
                .press_on_return()
                .focus_ring(1.0, -1.0, k.c.bg_accent)
                .hover_fill(k.c.hover)
                .child(self.code(&worktree.name).grow(1.0).min_w(0.0).truncate());
            if let Some(branch) = &worktree.branch {
                line = line.child(self.panel.meta(branch));
            } else {
                line = line.child(self.panel.meta("detached"));
            }
            if worktree.is_main {
                line = line.child(self.panel.marker("main", self.style.current));
            }
            if worktree.merged {
                line = line.child(self.panel.marker("merged", self.style.clean));
            }
            if worktree.prunable {
                line = line.child(self.panel.marker("prunable", self.style.dirty));
            }
            let counts = if worktree.dirty {
                format!(
                    "dirty ({} mod, {} untracked)",
                    worktree.modified_count, worktree.untracked_count
                )
            } else {
                "clean".to_owned()
            };
            line = line.child(self.panel.meta(&counts).shrink()).on_press(
                move |s: &mut State, _tx: &mut Tx| {
                    if let Some(work) = s.model.work_mut() {
                        work.select_worktree(target.clone());
                    }
                },
            );
            if !is_main {
                let worktree_id = worktree.id.clone();
                line = line.child(
                    Button::new("Remove")
                        .variant(ButtonVariant::Ghost)
                        .on_press(move |s: &mut State, _tx: &mut Tx| {
                            s.model
                                .dispatch(Action::WorktreeBeginRemove(worktree_id.clone()));
                        })
                        .build(k)
                        .key(format!("worktree-remove-{}", worktree.id))
                        .press_on_return(),
                );
            }
            entries.push(line);
            if let Some(removal) = &git.remove_worktree
                && removal.worktree_id == worktree.id
            {
                entries.push(self.worktree_removal(worktree, removal));
            }
        }
        body.children(entries)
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
