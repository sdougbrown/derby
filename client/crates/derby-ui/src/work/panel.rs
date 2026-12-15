use super::*;
use chrono::{DateTime, NaiveDate, Utc};
use derby_theme::{CODE, COLUMN, HEADING, Layout, TranscriptStyle};
use rune::{Color, Tx};
use rune_kit_core::{Button, ButtonVariant, Markdown};

pub(super) fn timestamp(time: DateTime<Utc>) -> String {
    time.format("%-d %b %Y, %H:%M UTC").to_string()
}

pub(super) fn view(s: &State, frame: Frame, project: &Project, style: WorkStyle) -> El {
    let work = &project.work;
    let panel = Panel { frame, style };
    let detail = work.tab == Tab::Ledger && work.date.is_some();
    let body = match work.tab {
        Tab::Source => return super::source::view(frame, project, style),
        Tab::Git => return super::git::view(panel, project),
        _ if !detail && matches!(work.fetch, Fetch::Loading | Fetch::Failed(..)) => {
            panel.progress(&work.fetch).unwrap()
        }
        Tab::Overview => panel.overview(project),
        Tab::Ledger => match work.date {
            Some(date) => panel.entry(s, work, date),
            None => panel.list(
                &work.ledger,
                Tab::Ledger,
                "No ledger entries yet",
                |entry| panel.ledger_row(entry),
            ),
        },
        Tab::Tasks => panel.list(&work.tasks, Tab::Tasks, "No tasks yet", |task| {
            panel.task_row(task)
        }),
        Tab::Automations => panel.list(
            &work.automations,
            Tab::Automations,
            "No automations yet",
            |automation| panel.automation_row(automation),
        ),
    };
    let width = if detail || work.tab == Tab::Overview {
        COLUMN
    } else {
        960.0
    };
    col().grow(1.0).min_h(0.0).shrink().w_full().child(
        col()
            .key(format!("{}-{}-{detail}", project.id, work.tab.key()))
            .scroll(Default::default())
            .w_full()
            .h_full()
            .px(frame.layout.gutter())
            .py(20.0)
            .child(row().w_full().center().child(body.w_full().max_w(width))),
    )
}

#[derive(Clone, Copy)]
pub(super) struct Panel {
    pub(super) frame: Frame,
    pub(super) style: WorkStyle,
}

impl Panel {
    pub(super) fn progress(&self, fetch: &Fetch) -> Option<El> {
        match fetch {
            Fetch::Loading => Some(self.meta("Loading…").role("status")),
            Fetch::Failed(error, token) => {
                Some(col().gap(8.).child(self.failure(error)).child(self.request(
                    "retry",
                    "Retry",
                    token.clone(),
                )))
            }
            _ => None,
        }
    }
    pub(super) fn request(&self, key: &str, label: &str, token: Option<String>) -> El {
        Button::new(label)
            .variant(ButtonVariant::Ghost)
            .on_press(move |s: &mut State| {
                if let Some(work) = s.model.work_mut() {
                    work.fetch = token.clone().map_or(Fetch::Refresh, Fetch::More);
                }
            })
            .build(self.frame.k)
            .key(key)
            .press_on_return()
    }
    pub(super) fn heading(&self, label: &str) -> El {
        text(label)
            .role("heading")
            .font(self.frame.k.text(HEADING))
            .color(self.frame.k.c.text_base)
    }
    pub(super) fn meta(&self, label: &str) -> El {
        text(label).font(self.style.cell).color(self.style.header)
    }
    pub(super) fn rule(&self) -> El {
        el().w_full().h(1.0).fill(self.style.rule)
    }
    fn overview(&self, project: &Project) -> El {
        let k = self.frame.k;
        let work = &project.work;
        let detail = work.detail.as_ref();
        let summary = detail
            .and_then(|d| d.status_summary.as_deref())
            .unwrap_or("No status yet");
        let mut status = col().gap(8.0).child(self.heading("Status")).child(
            text(summary)
                .font(k.ty.ui)
                .color(k.c.text_base)
                .wrap_anywhere(),
        );
        if let Some(sha) = detail.and_then(|d| d.git_head_sha.as_ref()) {
            status = status.child(
                text(format!("HEAD  {sha}"))
                    .font(k.text(CODE))
                    .color(self.style.header)
                    .wrap_anywhere(),
            );
        }
        let mut location = col().gap(8.0).child(
            text(&project.path)
                .font(k.text(CODE))
                .color(k.c.text_base)
                .wrap_anywhere(),
        );
        if let Some(detail) = detail {
            for (label, time) in [
                ("Created", detail.created_at),
                ("Updated", detail.updated_at),
            ] {
                location =
                    location.child(self.meta(&format!("{label}  {}", timestamp(time))).wrap());
            }
        }
        let fixture = || {
            let mut counts = Activity {
                ledger: work.ledger.all().count(),
                automations: work.automations.all().count(),
                ..Default::default()
            };
            for task in work.tasks.all() {
                counts.tasks[task.state as usize] += 1;
            }
            counts
        };
        let activity = work.activity.clone().unwrap_or_else(fixture);
        if work.activity.is_some() {
            location = location.child(self.request("refresh", "Refresh", None));
        }
        let mut counts = col().gap(8.0).child(self.heading("Activity"));
        for (label, count) in [
            ("Ledger entries", activity.ledger),
            ("Automations", activity.automations),
            ("Tasks", activity.tasks.iter().sum()),
        ] {
            counts = counts.child(
                row()
                    .child(
                        text(label)
                            .font(self.style.cell)
                            .color(k.c.text_base)
                            .w(144.0),
                    )
                    .child(
                        text(count.to_string())
                            .font(self.style.cell)
                            .color(k.c.text_base),
                    ),
            );
        }
        let states = [
            TaskState::Open,
            TaskState::InProgress,
            TaskState::Blocked,
            TaskState::Done,
        ]
        .map(|state| {
            let n = activity.tasks[state as usize];
            format!("{n} {}", state.label().to_lowercase())
        });
        col()
            .gap(20.0)
            .child(location)
            .child(self.rule())
            .child(status)
            .child(self.rule())
            .child(counts.child(self.meta(&states.join("  ·  ")).wrap()))
    }

    fn list<T>(&self, pages: &Pages<T>, tab: Tab, empty: &str, render: impl Fn(&T) -> El) -> El {
        let mut list = col();
        if !pages.items.is_empty() {
            if self.frame.layout == Layout::Wide {
                let (title, labels): (_, &[_]) = match tab {
                    Tab::Ledger => ("Objective", &[("Date", 124.0), ("Updated", 184.0)]),
                    Tab::Tasks => (
                        "Task",
                        &[("State", 108.0), ("Priority", 76.0), ("Updated", 184.0)],
                    ),
                    Tab::Automations => ("Automation", &[("Mode", 124.0), ("Status", 184.0)]),
                    Tab::Overview | Tab::Source | Tab::Git => unreachable!(),
                };
                list = list
                    .child(
                        self.line()
                            .child(self.meta(title).grow(1.0))
                            .children(labels.iter().map(|(label, w)| self.meta(label).w(*w))),
                    )
                    .child(self.rule());
            }
            list = list.children(pages.items.iter().map(render));
        } else if pages.error.is_none() {
            list = list.child(self.meta(empty));
        }
        let action = if let Some(error) = &pages.error {
            list = list.child(self.failure(error));
            matches!(error, ReadError::ServiceUnavailable(_)).then_some(("retry", "Retry"))
        } else {
            pages
                .next_page_token
                .as_ref()
                .map(|_| ("load-more", "Load more"))
        };
        if let Some((key, label)) = action {
            let token = pages.next_page_token.clone();
            list = list.child(
                row().pt(12.0).child(
                    Button::new(label)
                        .variant(ButtonVariant::Ghost)
                        .on_press(move |s: &mut State| {
                            if let Some(work) = s.model.work_mut().filter(|w| w.tab == tab) {
                                if !matches!(work.fetch, Fetch::Fixture) {
                                    work.fetch = token.clone().map_or(Fetch::Refresh, Fetch::More);
                                    return;
                                }
                                match tab {
                                    Tab::Ledger => work.ledger.load(&token),
                                    Tab::Tasks => work.tasks.load(&token),
                                    Tab::Automations => work.automations.load(&token),
                                    Tab::Overview | Tab::Source | Tab::Git => unreachable!(),
                                }
                            }
                        })
                        .build(self.frame.k)
                        .key(key)
                        .press_on_return(),
                ),
            );
        }
        list
    }
    pub(super) fn failure(&self, error: &ReadError) -> El {
        text(error.message())
            .role("alert")
            .pt(12.0)
            .color(self.style.failed)
            .font(self.frame.k.ty.ui)
            .wrap_anywhere()
    }

    pub(super) fn line(&self) -> El {
        row()
            .w_full()
            .h(self.style.row_height)
            .center_y()
            .gap(8.0)
            .px(4.0)
    }
    fn record(&self, title: &str, columns: impl IntoIterator<Item = El>, meta: El) -> El {
        let title = text(title)
            .font(self.style.cell)
            .color(self.frame.k.c.text_base);
        if self.frame.layout == Layout::Wide {
            self.line()
                .child(title.min_w(0.0).grow(1.0).truncate())
                .children(columns)
        } else {
            col()
                .w_full()
                .min_h(self.style.row_height)
                .py(10.0)
                .gap(4.0)
                .child(title.wrap_anywhere())
                .child(meta)
                .child(self.rule())
        }
    }
    fn ledger_row(&self, entry: &LedgerEntryRef) -> El {
        let k = self.frame.k;
        let title = entry.objective.as_deref().unwrap_or("Ledger entry");
        let date = entry.date;
        let day = date.format("%-d %b %Y").to_string();
        let updated = timestamp(entry.updated_at);
        self.record(
            title,
            [self.meta(&day).w(124.0), self.meta(&updated).w(184.0)],
            self.meta(&format!("{day}  ·  Updated {updated}")).wrap(),
        )
        .key(format!("ledger-{date}"))
        .role("button")
        .label(format!("{day}, {title}, updated {updated}"))
        .focusable(true)
        .press_on_return()
        .focus_ring(1.0, -1.0, k.c.bg_accent)
        .hover_fill(k.c.hover)
        .on_press(move |s: &mut State, tx: &mut Tx| {
            if let Some(work) = s.model.work_mut() {
                work.date = Some(date);
                tx.focus_when_shown("back-ledger", true);
            }
        })
    }
    pub(super) fn marker(&self, label: &str, color: Color) -> El {
        row()
            .center_y()
            .gap(6.0)
            .child(el().size(6.0, 6.0).radius(3.0).fill(color))
            .child(
                text(label)
                    .font(self.style.cell)
                    .color(self.frame.k.c.text_base)
                    .shrink()
                    .truncate(),
            )
    }
    fn task_row(&self, task: &Task) -> El {
        let marker = || {
            self.marker(
                task.state.label(),
                match task.state {
                    TaskState::Done => self.style.done,
                    TaskState::Blocked => self.style.failed,
                    TaskState::InProgress => self.style.waiting,
                    TaskState::Open => self.style.header,
                },
            )
        };
        let priority = task.priority.as_deref().unwrap_or("—");
        let updated = timestamp(task.updated_at);
        self.record(
            &task.title,
            [
                marker().w(108.0),
                self.meta(priority).w(76.0),
                self.meta(&updated).w(184.0),
            ],
            row().w_full().center_y().gap(8.0).child(marker()).child(
                self.meta(&format!("{priority}  ·  {updated}"))
                    .min_w(0.0)
                    .shrink()
                    .wrap(),
            ),
        )
        .key(format!("task-{}", task.id))
        .role("group")
        .label(&task.title)
    }
    fn automation_row(&self, a: &Automation) -> El {
        let status = a.status.as_deref().unwrap_or("No status yet");
        let marker = || {
            self.marker(
                status,
                match status {
                    "Succeeded" => self.style.done,
                    "Waiting" => self.style.waiting,
                    "Failed" => self.style.failed,
                    _ => self.style.header,
                },
            )
            .label(status)
        };
        self.record(
            &a.name,
            [self.meta(&a.mode).w(124.0), marker().w(184.0)],
            row()
                .w_full()
                .center_y()
                .gap(12.0)
                .child(self.meta(&a.mode))
                .child(marker().shrink().min_w(0.0)),
        )
        .key(format!("automation-{}", a.id))
        .role("group")
        .label(&a.name)
    }

    fn entry(&self, s: &State, work: &Work, date: NaiveDate) -> El {
        let k = self.frame.k;
        let index = work.ledger.items.iter().position(|e| e.date == date);
        let mut nav = row().w_full().gap(4.0);
        for (key, label, destination) in [
            ("back-ledger", "Back", None),
            (
                "previous-entry",
                "Previous",
                index.and_then(|i| i.checked_sub(1)),
            ),
            ("next-entry", "Next", index.map(|i| i + 1)),
        ] {
            let target = destination
                .and_then(|i| work.ledger.items.get(i))
                .map(|e| e.date);
            let back = key == "back-ledger";
            let token = (destination == Some(work.ledger.items.len()))
                .then(|| work.ledger.next_page_token.clone())
                .flatten();
            let disabled = !back && target.is_none() && token.is_none();
            nav = nav.child(
                Button::new(label)
                    .variant(ButtonVariant::Ghost)
                    .disabled(disabled)
                    .on_press(move |s: &mut State, tx: &mut Tx| {
                        if let Some(work) = s.model.work_mut() {
                            if let Some(next) = &token {
                                if !matches!(work.fetch, Fetch::Fixture) {
                                    work.fetch = Fetch::More(next.clone());
                                    return;
                                }
                                work.ledger.load(&token);
                            }
                            work.date = destination
                                .and_then(|i| work.ledger.items.get(i))
                                .map(|e| e.date);
                            if back {
                                let key = format!("ledger-{date}");
                                tx.focus_when_shown(key.clone(), true);
                                tx.scroll_into_view(key);
                            } else {
                                tx.focus_when_shown("back-ledger", true);
                            }
                        }
                    })
                    .build(k)
                    .key(key)
                    .press_on_return(),
            );
        }
        let body = col()
            .gap(12.0)
            .child(nav)
            .child(self.heading(&date.format("%-d %B %Y").to_string()));
        if let Some(progress) = self.progress(&work.fetch) {
            return body.child(progress);
        }
        let Some(entry) = work.entries.get(&date) else {
            return body.child(self.failure(&ReadError::NotFound(
                "This entry is no longer available.".into(),
            )));
        };
        let style = TranscriptStyle::new(k, s.appearance.density, self.frame.layout);
        body.child(self.meta(&format!("Updated {}", timestamp(entry.updated_at))))
            .child(self.rule())
            .child(
                Markdown::borrowed()
                    .style(style.markdown)
                    .scroll_wide(true)
                    .wrap_anywhere(true)
                    .tasks_read_only()
                    .selectable(true)
                    .build_str(k, &entry.markdown),
            )
    }
}
