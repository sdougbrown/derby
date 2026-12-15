use super::*;
use crate::work::panel::timestamp;
use chrono::{DateTime, Utc};

#[derive(Clone, Debug, Default)]
pub struct Branches {
    pub current: String,
    pub items: Vec<Branch>,
}

#[derive(Clone, Debug)]
pub struct Branch {
    pub name: String,
    pub is_head: bool,
    pub last_commit_sha: String,
}

#[derive(Clone, Debug)]
pub struct LogEntry {
    pub commit_sha: String,
    pub subject: String,
    pub author_name: Option<String>,
    pub committed_at: DateTime<Utc>,
}

impl View {
    pub(super) fn branches(&self, git: &Git) -> El {
        if let Some(error) = &git.branches_error {
            return self.failure(error, |g, _| g.branches_error = None);
        }
        let branches = &git.branches;
        let mut body = col()
            .w_full()
            .child(
                self.panel
                    .line()
                    .child(self.panel.heading("Local branches").grow(1.0))
                    .child(self.panel.meta("Read-only")),
            )
            .child(self.panel.rule());
        let detached = branches.current == "HEAD";
        let heads: Vec<_> = branches
            .items
            .iter()
            .filter(|b| b.is_head)
            .map(|b| b.name.as_str())
            .collect();
        let agrees = if detached {
            heads.is_empty()
        } else {
            heads == [branches.current.as_str()]
        };
        if !agrees && !branches.current.is_empty() {
            let names = if heads.is_empty() {
                "none".into()
            } else {
                heads.join(", ")
            };
            body = body.child(
                self.panel
                    .meta(&format!(
                        "Branch mismatch: current is {}; HEAD marks {names}.",
                        branches.current
                    ))
                    .wrap_anywhere(),
            );
        } else if detached {
            body = body.child(self.panel.meta("Detached HEAD"));
        }
        if branches.items.is_empty() {
            return body.child(self.panel.meta("No local branches").pt(12.0));
        }
        body.children(branches.items.iter().map(|branch| {
            let mut line = self
                .panel
                .line()
                .role("group")
                .label(&branch.name)
                .child(self.code(&branch.name).grow(1.0).min_w(0.0).truncate());
            if agrees && branch.is_head {
                line = line.child(self.panel.marker("Current", self.style.current));
            }
            line.child(self.sha(&branch.last_commit_sha))
        }))
    }

    pub(super) fn log(&self, git: &Git, fetch: &crate::work::Fetch) -> El {
        let pages = &git.log;
        let body = col()
            .w_full()
            .children(pages.items.iter().map(|entry| self.entry(entry, git)));
        let token = pages.next_page_token.clone();
        if let Some(error) = &pages.error {
            return body.child(self.failure(error, move |g, _| g.log.load(&token)));
        }
        if pages.items.is_empty() && token.is_none() {
            return body.child(self.panel.meta("No commits yet"));
        }
        if !matches!(fetch, crate::work::Fetch::Fixture) {
            return match token {
                Some(t) => body.child(self.panel.request("load-more", "Load more", Some(t))),
                None => body,
            };
        }
        body.child(
            row().pt(12.0).child(
                Button::new("Load more")
                    .variant(ButtonVariant::Ghost)
                    .disabled(token.is_none())
                    .on_press(move |s: &mut State| {
                        if let Some(git) = current(s)
                            && token.is_some()
                        {
                            git.log.load(&token);
                        }
                    })
                    .build(self.panel.frame.k)
                    .key("load-more")
                    .press_on_return(),
            ),
        )
    }

    fn entry(&self, entry: &LogEntry, git: &Git) -> El {
        let k = self.panel.frame.k;
        let sha = entry.commit_sha.clone();
        let expanded = git.expanded.as_ref() == Some(&sha);
        let date = timestamp(entry.committed_at);
        let full_date = entry.committed_at.to_rfc3339();
        let author = entry
            .author_name
            .as_ref()
            .map(|name| format!("{name}  ·  "))
            .unwrap_or_default();
        let mut body = col().w_full().py(8.0).px(4.0).gap(4.0).child(
            text(&entry.subject)
                .font(k.ty.ui_medium)
                .color(k.c.text_base)
                .wrap_anywhere(),
        );
        if expanded {
            body = body.child(self.code(&sha).wrap_anywhere()).child(
                self.panel
                    .meta(&format!("{author}{full_date}"))
                    .wrap_anywhere(),
            );
        } else {
            body = body.child(
                row()
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .child(self.sha(&sha))
                    .child(
                        self.panel
                            .meta(&format!("{author}{date}"))
                            .color(self.style.metadata)
                            .min_w(0.0)
                            .shrink()
                            .wrap_anywhere(),
                    ),
            );
        }
        body.key(format!("log-{sha}"))
            .role("button")
            .label(format!("{}, {sha}, {author}{full_date}", entry.subject))
            .expanded(expanded)
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .hover_fill(k.c.hover)
            .on_press(move |s: &mut State| {
                if let Some(git) = current(s) {
                    git.expanded = (!expanded).then(|| sha.clone());
                }
            })
            .child(self.panel.rule())
    }
}
