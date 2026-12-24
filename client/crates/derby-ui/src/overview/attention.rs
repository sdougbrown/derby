use super::*;
use derby_hosts::HostId;
use derby_theme::{HEADING, Layout};
use derby_wire::derby;
use rune::{Color, Tx};
use rune_kit_core::TextInput;
use std::collections::{BTreeMap, BTreeSet};

/// The hub's conversation list, or the local supervisors' rows when no hub is
/// configured. Every row is peer-authored data and renders as text.
#[derive(Default)]
pub struct Attention {
    /// `hub` when the rows came from the broker, `local` when they came from
    /// this host's supervisors.
    pub source: Option<String>,
    /// Set when the hub was configured but did not answer. The rows then come
    /// from local supervisors.
    pub hub_error: Option<String>,
    pub rows: Vec<derby::AvenorConversation>,
    /// The row a press highlighted without opening anything.
    pub selected: Option<String>,
    pub load: Load,
    pub show_ended: bool,
    pub filter: rune::TextEdit,
}

fn is_ended(row: &derby::AvenorConversation) -> bool {
    row.status
        .as_deref()
        .is_some_and(|status| status.eq_ignore_ascii_case("ended"))
}

fn matches_filter(row: &derby::AvenorConversation, query: &str) -> bool {
    if query.is_empty() {
        return true;
    }
    [
        Some(row.label.as_str()),
        row.dir.as_deref().map(String::as_str),
        row.working_on.as_deref().map(String::as_str),
        row.backend.as_deref().map(String::as_str),
        row.node.as_deref().map(String::as_str),
    ]
    .into_iter()
    .flatten()
    .any(|field| field.to_lowercase().contains(query))
}

/// The session a row opens, when a conversation anywhere carries one that
/// exists on a connected host. The backend does not decide reachability.
pub(crate) fn opens_session(
    row: &derby::AvenorConversation,
    exists: &dyn Fn(&str) -> bool,
) -> Option<String> {
    let session = row.session_id.as_deref()?;
    exists(session).then(|| session.to_owned())
}

/// One conversation placed under its parent. `depth` is the nesting level.
pub(crate) struct Placed<'a> {
    pub row: &'a derby::AvenorConversation,
    pub depth: usize,
}

/// One directory's conversations, parents before children.
pub(crate) struct DirGroup<'a> {
    pub dir: String,
    pub rows: Vec<Placed<'a>>,
}

/// One node and its directories, in directory order.
pub(crate) struct NodeGroup<'a> {
    pub node: String,
    pub dirs: Vec<DirGroup<'a>>,
}

fn present(value: Option<&str>) -> &str {
    value.unwrap_or("—")
}

/// `$HOME` and everything below it read as `~`, so two machines' rows line up.
pub(crate) fn display_dir(dir: Option<&str>, home: Option<&str>) -> String {
    let Some(dir) = dir else {
        return "—".into();
    };
    let Some(home) = home.filter(|home| !home.is_empty()) else {
        return dir.into();
    };
    if dir == home {
        return "~".into();
    }
    match dir
        .strip_prefix(home)
        .and_then(|rest| rest.strip_prefix('/'))
    {
        Some(rest) => format!("~/{rest}"),
        None => dir.into(),
    }
}

pub(crate) fn home() -> Option<String> {
    std::env::var("HOME").ok().filter(|home| !home.is_empty())
}

/// Group conversations by node, then directory, nesting each under its parent.
/// A parent outside the group leaves its row at the top; a cycle stops at the
/// rows already placed.
pub(crate) fn grouped<'a>(
    rows: impl IntoIterator<Item = &'a derby::AvenorConversation>,
    home: Option<&str>,
) -> Vec<NodeGroup<'a>> {
    let mut buckets: BTreeMap<(String, String), Vec<&'a derby::AvenorConversation>> =
        BTreeMap::new();
    for row in rows {
        let key = (
            row.node
                .as_deref()
                .map_or("local", String::as_str)
                .to_owned(),
            display_dir(row.dir.as_deref().map(String::as_str), home),
        );
        buckets.entry(key).or_default().push(row);
    }
    let mut groups: Vec<NodeGroup<'a>> = Vec::new();
    for ((node, dir), rows) in buckets {
        let dir = DirGroup {
            dir,
            rows: nest(rows),
        };
        if let Some(group) = groups.last_mut().filter(|group| group.node == node) {
            group.dirs.push(dir);
        } else {
            groups.push(NodeGroup {
                node,
                dirs: vec![dir],
            });
        }
    }
    groups
}

fn nest(mut rows: Vec<&derby::AvenorConversation>) -> Vec<Placed<'_>> {
    let ids: BTreeSet<String> = rows
        .iter()
        .map(|row| row.conversation_id.to_string())
        .collect();
    let mut children: BTreeMap<String, Vec<&derby::AvenorConversation>> = BTreeMap::new();
    let mut roots = vec![];
    for row in rows.drain(..) {
        let id = row.conversation_id.to_string();
        match row.parent_conversation_id.as_deref() {
            Some(parent) if parent.as_str() != id && ids.contains(parent.as_str()) => {
                children.entry(parent.clone()).or_default().push(row)
            }
            _ => roots.push(row),
        }
    }
    rows.clear();
    let mut placed = vec![];
    let mut seen = BTreeSet::new();
    roots.sort_by_key(|row| {
        (
            std::cmp::Reverse(row.activity_at.unwrap_or(0)),
            row.label.clone(),
        )
    });
    for root in roots {
        place(root, 0, &mut children, &mut seen, &mut placed);
    }
    placed
}

fn place<'a>(
    row: &'a derby::AvenorConversation,
    depth: usize,
    children: &mut BTreeMap<String, Vec<&'a derby::AvenorConversation>>,
    seen: &mut BTreeSet<String>,
    placed: &mut Vec<Placed<'a>>,
) {
    if depth > 8 || !seen.insert(row.conversation_id.to_string()) {
        return;
    }
    placed.push(Placed { row, depth });
    let mut kids = children
        .remove(&row.conversation_id.to_string())
        .unwrap_or_default();
    kids.sort_by_key(|row| {
        (
            std::cmp::Reverse(row.activity_at.unwrap_or(0)),
            row.label.clone(),
        )
    });
    for kid in kids {
        place(kid, depth + 1, children, seen, placed);
    }
}

fn controls(frame: Frame, attention: &Attention, ended_count: usize) -> El {
    let k = frame.k;
    let c = &k.c;
    let chip_height = frame.layout.target(26.0);
    let filter = TextInput::new(&attention.filter)
        .label("Filter conversations")
        .placeholder("Filter conversations")
        .width(None)
        .height(frame.layout.target(32.0))
        .text_style(k.ty.ui)
        .on_edit_opt(|s: &mut State| Some(&mut s.model.overview_mut()?.attention.filter))
        .build(k)
        .key("overview-attention-filter");
    let chip = |key: &'static str, label: String, active: bool, show: bool| {
        row()
            .key(key)
            .role("button")
            .label(&label)
            .a11y_selected(active)
            .focusable(true)
            .press_on_return()
            .h(chip_height)
            .px(8.0)
            .center_y()
            .radius(k.radius.md)
            .border(1.0, if active { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
            .fill(if active {
                c.layer_01
            } else {
                Color::TRANSPARENT
            })
            .child(
                text(&label)
                    .font(if active { k.ty.ui_medium } else { k.ty.ui })
                    .color(if active { c.text_base } else { c.text_muted }),
            )
            .on_press(move |s: &mut State, _tx: &mut Tx| {
                if let Some(attention) = s.model.overview_mut().map(|o| &mut o.attention) {
                    attention.show_ended = show;
                }
            })
    };
    row()
        .w_full()
        .gap(6.0)
        .center_y()
        .flex_wrap()
        .child(filter.grow(1.0).min_w(180.0).shrink())
        .child(chip(
            "overview-attention-active",
            "Active only".into(),
            !attention.show_ended,
            false,
        ))
        .child(chip(
            "overview-attention-ended",
            format!("Show ended ({ended_count})"),
            attention.show_ended,
            true,
        ))
}

pub(super) fn view(s: &State, frame: Frame, attention: &Attention, style: WorkStyle) -> El {
    let k = frame.k;
    let mut body = col().w_full().gap(10.0);
    if let Some(message) = attention.load.message() {
        body = body.child(failure(style, message));
    }
    if let Some(message) = attention.hub_error.as_deref() {
        body = body.child(
            text(format!(
                "The hub did not answer, so these rows come from local supervisors: {message}"
            ))
            .key("overview-hub-error")
            .role("alert")
            .font(style.cell)
            .color(style.header)
            .px(8.0)
            .py(6.0)
            .radius(k.radius.md)
            .fill(k.c.layer_01)
            .wrap(),
        );
    }
    let query = attention.filter.text.trim().to_lowercase();
    let ended_count = attention
        .rows
        .iter()
        .filter(|row| is_ended(row) && matches_filter(row, &query))
        .count();
    body = body.child(controls(frame, attention, ended_count));
    let mut urgent: Vec<&derby::AvenorConversation> = attention
        .rows
        .iter()
        .filter(|row| row.pending_permission && matches_filter(row, &query))
        .collect();
    urgent.sort_by_key(|row| std::cmp::Reverse(row.activity_at.unwrap_or(0)));
    body = body.child(section(style, "Needs attention"));
    if urgent.is_empty() {
        body = body.child(muted(style, "Nothing is waiting for a decision."));
    } else {
        body = body.children(
            urgent
                .into_iter()
                .map(|row| conversation(s, frame, attention, row, 0, 12.0, style)),
        );
    }
    body = body.child(rule(style));
    let source = match attention.source.as_deref() {
        Some("hub") => "Avenor hub",
        Some("local") => "Local supervisors",
        _ => "Avenor conversations",
    };
    body = body.child(section(style, source));
    if attention.rows.is_empty() && attention.load == Load::Ready {
        body = body.child(muted(style, "No conversations are known to this host."));
    }
    let listed: Vec<&derby::AvenorConversation> = attention
        .rows
        .iter()
        .filter(|row| matches_filter(row, &query) && (attention.show_ended || !is_ended(row)))
        .collect();
    for node in grouped(listed.iter().copied(), home().as_deref()) {
        body = body.child(
            row()
                .w_full()
                .pt(8.0)
                .pb(2.0)
                .center_y()
                .gap(8.0)
                .child(text(&node.node).font(k.text(HEADING)).color(k.c.text_base)),
        );
        for dir in node.dirs {
            body = body.child(
                text(&dir.dir)
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .pl(12.0)
                    .pt(4.0)
                    .w_full()
                    .truncate(),
            );
            body = body.children(dir.rows.into_iter().map(|placed| {
                conversation(s, frame, attention, placed.row, placed.depth, 24.0, style)
            }));
        }
    }
    body
}

#[cfg(not(target_arch = "wasm32"))]
pub(super) fn host_with_session(s: &State, session: &str) -> Option<HostId> {
    s.hosts()
        .find(|(_, model)| model.session(session).is_some())
        .map(|(host, _)| host.id.clone())
}

#[cfg(target_arch = "wasm32")]
pub(super) fn host_with_session(_: &State, _: &str) -> Option<HostId> {
    None
}

pub(super) fn has_session(s: &State, session: &str) -> bool {
    s.model.session(session).is_some() || host_with_session(s, session).is_some()
}

fn status_color(k: &rune_kit_core::Kit, waiting: bool, status: &str) -> rune::Color {
    if waiting {
        return k.c.warning.fg;
    }
    match status.to_ascii_lowercase().as_str() {
        "running" | "working" | "active" => k.c.bg_accent,
        "failed" | "error" => k.c.danger.fg,
        "idle" | "done" | "parked" => k.c.success.fg,
        _ => k.c.text_muted,
    }
}

fn conversation(
    s: &State,
    frame: Frame,
    attention: &Attention,
    entry: &derby::AvenorConversation,
    depth: usize,
    indent: f32,
    style: WorkStyle,
) -> El {
    let k = frame.k;
    let id = entry.conversation_id.to_string();
    let target = opens_session(entry, &|session| has_session(s, session));
    let selected = attention.selected.as_deref() == Some(id.as_str());
    let backend = present(entry.backend.as_deref().map(String::as_str));
    let model = present(entry.model.as_deref().map(String::as_str));
    let status = present(entry.status.as_deref().map(String::as_str));
    let working = entry.working_on.as_deref().map_or("", String::as_str);
    let waiting = entry.pending_permission;
    let mut label = format!("{id}, {backend}, {model}");
    if !status.is_empty() && status != "—" {
        label.push_str(", ");
        label.push_str(status);
    }
    if waiting {
        label.push_str(", waiting for a decision");
    }
    if !working.is_empty() {
        label.push_str(", ");
        label.push_str(working);
    }
    let key = format!("overview-conversation-{id}");
    let highlight = id.clone();
    let press = move |s: &mut State, tx: &mut Tx| match &target {
        Some(session) => {
            let owner = if s.model.session(session).is_some() {
                s.active_host().cloned()
            } else {
                host_with_session(s, session)
            };
            if s.activate_host(owner.as_ref()) {
                s.perform(frame, Action::Select(session.clone()), tx)
            }
        }
        None => {
            if let Some(overview) = s.model.overview_mut() {
                overview.attention.selected = Some(highlight.clone());
            }
        }
    };
    let marker = el()
        .size(7.0, 7.0)
        .radius(3.5)
        .fill(status_color(
            k,
            waiting,
            entry.status.as_deref().map_or("", String::as_str),
        ))
        .a11y_hidden();
    let name = text(&entry.label)
        .font(k.ty.ui_medium)
        .color(if selected {
            k.c.bg_accent
        } else {
            k.c.text_base
        })
        .truncate()
        .min_w(0.0)
        .shrink();
    let meta = format!("{backend} · {model} · {status}");
    let hint = entry
        .working_on
        .as_deref()
        .map(String::as_str)
        .filter(|text| !text.is_empty());
    let detail = if frame.layout == Layout::Wide {
        row()
            .w_full()
            .h(style.row_height)
            .center_y()
            .gap(8.0)
            .pl(indent + depth as f32 * 14.0)
            .pr(8.0)
            .radius(k.radius.md)
            .child(marker)
            .child(name.grow(1.0))
            .child(text(&meta).font(style.cell).color(style.header).shrink())
            .children(hint.map(|hint| {
                text(hint)
                    .font(style.cell)
                    .color(k.c.text_muted)
                    .max_w(280.0)
                    .truncate()
                    .a11y_hidden()
            }))
    } else {
        col()
            .w_full()
            .py(6.0)
            .gap(2.0)
            .pl(indent + depth as f32 * 14.0)
            .pr(8.0)
            .child(
                row()
                    .gap(8.0)
                    .center_y()
                    .child(marker)
                    .child(name.grow(1.0)),
            )
            .child(text(&meta).font(k.ty.small).color(style.header).wrap())
    };
    detail
        .key(key)
        .role("button")
        .label(label)
        .focusable(true)
        .press_on_return()
        .focus_ring(1.0, -1.0, k.c.bg_accent)
        .hover_fill(k.c.hover)
        .fill(if selected {
            k.c.pressed
        } else {
            rune::Color::TRANSPARENT
        })
        .on_press(press)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::{Value, json};

    #[derive(Default)]
    struct Conv<'a> {
        id: &'a str,
        parent: Option<&'a str>,
        node: &'a str,
        dir: Option<&'a str>,
        backend: &'a str,
        session: Option<&'a str>,
        waiting: bool,
        activity: u64,
    }

    fn conversation(conv: Conv<'_>) -> derby::AvenorConversation {
        let mut value = json!({
            "conversation_id": conv.id,
            "label": format!("Label {}", conv.id),
            "node": conv.node,
            "kind": "poo",
            "backend": if conv.backend.is_empty() { "poo" } else { conv.backend },
            "model": "horse",
            "status": "running",
            "working_on": "wiring the surface",
            "pending_permission": conv.waiting,
            "activity_at": conv.activity,
        });
        let map = value.as_object_mut().unwrap();
        for (key, field) in [
            ("parent_conversation_id", conv.parent),
            ("dir", conv.dir),
            ("session_id", conv.session),
        ] {
            if let Some(field) = field {
                map.insert(key.into(), Value::from(field));
            }
        }
        serde_json::from_value(value).unwrap()
    }

    #[test]
    fn conversations_group_by_node_then_dir_and_nest_children() {
        let rows = vec![
            conversation(Conv {
                id: "root",
                node: "rocky",
                dir: Some("/home/me/Code/derby"),
                activity: 40,
                ..Default::default()
            }),
            conversation(Conv {
                id: "child",
                parent: Some("root"),
                node: "rocky",
                dir: Some("/home/me/Code/derby"),
                activity: 30,
                ..Default::default()
            }),
            conversation(Conv {
                id: "grandchild",
                parent: Some("child"),
                node: "rocky",
                dir: Some("/home/me/Code/derby"),
                activity: 20,
                ..Default::default()
            }),
            conversation(Conv {
                id: "orphan",
                parent: Some("elsewhere"),
                node: "rocky",
                dir: Some("/home/me/Code/derby"),
                activity: 10,
                ..Default::default()
            }),
            conversation(Conv {
                id: "other",
                node: "scenty",
                dir: Some("/home/me/Code/derby"),
                activity: 50,
                ..Default::default()
            }),
            conversation(Conv {
                id: "tyre",
                node: "rocky",
                dir: Some("/home/me/Code/tyre"),
                activity: 5,
                ..Default::default()
            }),
        ];
        let groups = grouped(&rows, Some("/home/me"));
        let shape: Vec<_> = groups
            .iter()
            .map(|group| {
                (
                    group.node.as_str(),
                    group
                        .dirs
                        .iter()
                        .map(|dir| {
                            (
                                dir.dir.as_str(),
                                dir.rows
                                    .iter()
                                    .map(|placed| {
                                        (placed.row.conversation_id.to_string(), placed.depth)
                                    })
                                    .collect::<Vec<_>>(),
                            )
                        })
                        .collect::<Vec<_>>(),
                )
            })
            .collect();
        assert_eq!(
            shape,
            vec![
                (
                    "rocky",
                    vec![
                        (
                            "~/Code/derby",
                            vec![
                                ("root".to_owned(), 0),
                                ("child".to_owned(), 1),
                                ("grandchild".to_owned(), 2),
                                ("orphan".to_owned(), 0),
                            ],
                        ),
                        ("~/Code/tyre", vec![("tyre".to_owned(), 0)]),
                    ],
                ),
                (
                    "scenty",
                    vec![("~/Code/derby", vec![("other".to_owned(), 0)])],
                ),
            ]
        );
    }

    #[test]
    fn directories_collapse_home_and_unknowns_stay_put() {
        assert_eq!(display_dir(Some("/home/me"), Some("/home/me")), "~");
        assert_eq!(
            display_dir(Some("/home/me/Code/derby"), Some("/home/me")),
            "~/Code/derby"
        );
        assert_eq!(
            display_dir(Some("/home/melon/Code"), Some("/home/me")),
            "/home/melon/Code"
        );
        assert_eq!(display_dir(Some("/srv/derby"), None), "/srv/derby");
        assert_eq!(display_dir(None, Some("/home/me")), "—");
    }

    #[test]
    fn a_row_opens_any_backend_session_that_exists_here() {
        let existing = |id: &str| id == "s1";
        let ours = conversation(Conv {
            id: "a",
            node: "rocky",
            session: Some("s1"),
            ..Default::default()
        });
        let away = conversation(Conv {
            id: "b",
            node: "rocky",
            session: Some("s2"),
            ..Default::default()
        });
        let harness = conversation(Conv {
            id: "c",
            node: "rocky",
            backend: "claude-code",
            session: Some("s1"),
            ..Default::default()
        });
        let agy = conversation(Conv {
            id: "e",
            node: "rocky",
            backend: "agy",
            session: Some("s1"),
            ..Default::default()
        });
        let sessionless = conversation(Conv {
            id: "d",
            node: "rocky",
            ..Default::default()
        });
        assert_eq!(opens_session(&ours, &existing), Some("s1".into()));
        assert_eq!(opens_session(&away, &existing), None);
        assert_eq!(opens_session(&harness, &existing), Some("s1".into()));
        assert_eq!(opens_session(&agy, &existing), Some("s1".into()));
        assert_eq!(opens_session(&sessionless, &existing), None);
    }

    #[test]
    fn attention_text_filter_matches_label_dir_working_backend_and_node() {
        let row = conversation(Conv {
            id: "a",
            node: "scenty",
            dir: Some("/srv/release"),
            backend: "claude-code",
            ..Default::default()
        });
        for query in [
            "label a",
            "release",
            "wiring the surface",
            "claude",
            "scenty",
        ] {
            assert!(matches_filter(&row, query), "{query}");
        }
        assert!(!matches_filter(&row, "unmatched"));
    }

    #[test]
    #[cfg(not(target_arch = "wasm32"))]
    fn attention_hides_ended_rows_and_filters_by_text() {
        use rune::{Key, KeyEvent, Runtime};
        fn runtime(rows: Value) -> Runtime<State> {
            let mut s = State::default();
            s.model.avenor = Some(derby_wire::AvenorCapability {
                version: 1,
                hub: true,
                operator: false,
                workflows: false,
            });
            s.model.dispatch(crate::model::Action::OpenOverview);
            let overview = s.model.overview_mut().unwrap();
            overview.attention.rows = serde_json::from_value(rows).unwrap();
            overview.attention.load = Load::Ready;
            let mut rt = crate::app()
                .with_state(s)
                .headless_runtime((1280.0, 800.0), rune::Env::new(true, 1.0));
            rt.frame(0.0);
            rt
        }
        fn click(rt: &mut Runtime<State>, key: &str) {
            let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
            rt.pointer_down(x, y);
            rt.pointer_up(x, y);
            rt.frame(0.3);
        }
        fn contains(rt: &Runtime<State>, needle: &str) -> bool {
            rt.accessibility_json().to_string().contains(needle)
        }
        let mut rt = runtime(json!([
            {
                "conversation_id": "active",
                "label": "Active conversation",
                "node": "rocky",
                "kind": "poo",
                "status": "running",
                "backend": "poo",
                "model": "horse",
                "dir": "/srv/active",
                "working_on": "active work",
                "pending_permission": false,
                "activity_at": 3
            },
            {
                "conversation_id": "ended-quiet",
                "label": "Ended quiet conversation",
                "node": "rocky",
                "kind": "poo",
                "status": "ended",
                "backend": "poo",
                "model": "horse",
                "dir": "/srv/old",
                "working_on": "old work",
                "pending_permission": false,
                "activity_at": 2
            },
            {
                "conversation_id": "ended-pending",
                "label": "Ended pending conversation",
                "node": "rocky",
                "kind": "poo",
                "status": "ended",
                "backend": "poo",
                "model": "horse",
                "dir": "/srv/wait",
                "working_on": "needs a decision",
                "pending_permission": true,
                "activity_at": 1
            }
        ]));
        assert!(contains(&rt, "Active conversation"));
        assert!(!contains(&rt, "Ended quiet conversation"));
        assert!(contains(&rt, "Ended pending conversation"));
        assert!(contains(&rt, "Show ended (2)"));

        click(&mut rt, "overview-attention-ended");
        assert!(contains(&rt, "Ended quiet conversation"));

        click(&mut rt, "overview-attention-active");
        assert!(!contains(&rt, "Ended quiet conversation"));

        click(&mut rt, "overview-attention-filter");
        rt.key(KeyEvent::from(Key::Text("needs a decision".into())));
        rt.frame(0.3);
        assert!(contains(&rt, "Ended pending conversation"));
        assert!(!contains(&rt, "Active conversation"));
    }

    #[test]
    #[cfg(not(target_arch = "wasm32"))]
    fn attention_opens_an_agy_session_on_an_inactive_host() {
        use crate::model::{Action, ActiveView, Session};
        let mut s = State::default();
        crate::launch::hosts_scene(&mut s, true);
        let studio = HostId::new("studio").unwrap();
        s.host_model_mut(Some(&studio)).unwrap().page(vec![Session {
            id: "agy-1".into(),
            title: "Studio agy session".into(),
            project_id: None,
            harness: Some(derby_wire::derby::HarnessName::Agy),
            placement: None,
            room_id: None,
            can_fork: false,
            working_dir: "-".into(),
            untitled: false,
            live: false,
            running: false,
            active_jobs: 0,
            active_feeds: 0,
            terminal: false,
            created_at: None,
            last_activity: None,
            worktree_id: None,
            worktree_name: None,
            worktree_gone: false,
        }]);
        s.model.avenor = Some(derby_wire::AvenorCapability {
            version: 1,
            hub: false,
            operator: false,
            workflows: false,
        });
        s.model.dispatch(Action::OpenOverview);
        let overview = s.model.overview_mut().unwrap();
        overview.attention.rows = serde_json::from_value(json!([{
            "conversation_id": "conv-agy",
            "label": "Studio agy conversation",
            "node": "scenty",
            "kind": "poo",
            "status": "running",
            "backend": "agy",
            "model": "gemini-flash",
            "dir": "/srv/release",
            "session_id": "agy-1",
            "working_on": "the release",
            "pending_permission": false,
            "activity_at": 1
        }]))
        .unwrap();
        overview.attention.load = Load::Ready;
        let mut rt = crate::app()
            .with_state(s)
            .headless_runtime((1280.0, 800.0), rune::Env::new(true, 1.0));
        rt.frame(0.0);
        let (x, y) = rt.find("overview-conversation-conv-agy").unwrap();
        rt.pointer_down(x, y);
        rt.pointer_up(x, y);
        rt.frame(0.3);
        assert_eq!(rt.state.active_host(), Some(&studio));
        assert_eq!(rt.state.model.selected_id(), Some("agy-1"));
        assert_eq!(rt.state.model.view(), ActiveView::Session);
    }
}
