//! The overview's fixture scenes. Each seeds the state a read would have
//! produced, so the screen renders without a host.
use crate::{
    State,
    model::Action,
    overview::{Conflict, Groups, Load, Overview, Tab, WorkflowDetail, Workflows},
};
use derby_wire::AvenorCapability;
use serde_json::{Value, json};

fn open(s: &mut State, operator: bool, tab: Tab) -> &mut Overview {
    s.model.avenor = Some(AvenorCapability {
        version: 1,
        hub: true,
        operator,
        workflows: true,
    });
    s.model.dispatch(Action::OpenOverview);
    let overview = s.model.overview_mut().expect("overview");
    overview.tab = tab;
    overview
}

fn conversations() -> Value {
    json!([
        {
            "conversation_id": "conv_avenor_surface",
            "label": "Avenor surface",
            "node": "rocky",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "deepseek-v4.1-flash",
            "dir": "~/Code/derby",
            "working_on": "the overview and groups board",
            "pending_permission": false,
            "activity_at": 1766350000
        },
        {
            "conversation_id": "conv_group_operator",
            "parent_conversation_id": "conv_avenor_surface",
            "label": "Group operator credential",
            "node": "rocky",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "deepseek-v4.1-flash",
            "dir": "~/Code/derby",
            "working_on": "the operator token file",
            "pending_permission": false,
            "activity_at": 1766340000
        },
        {
            "conversation_id": "conv_status_children",
            "parent_conversation_id": "conv_avenor_surface",
            "label": "Status feed children",
            "node": "rocky",
            "kind": "poo",
            "status": "waiting",
            "backend": "poo",
            "model": "deepseek-v4.1-flash",
            "dir": "~/Code/derby",
            "working_on": "the child roll-up",
            "pending_permission": true,
            "activity_at": 1766350100
        },
        {
            "conversation_id": "conv_forecast",
            "label": "Tide forecast review",
            "node": "scenty",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "claude-haiku-4.5",
            "dir": "~/Code/tide",
            "working_on": "the station merge",
            "pending_permission": false,
            "activity_at": 1766330000
        },
        {
            "conversation_id": "conv_release",
            "label": "Release checklist",
            "node": "rocky",
            "kind": "claude-code",
            "status": "idle",
            "backend": "claude-code",
            "model": "claude-sonnet-4.5",
            "dir": "/srv/release",
            "working_on": "waiting for a tag",
            "pending_permission": false,
            "activity_at": 1766320000
        },
        {
            "conversation_id": "conv_here",
            "label": "Route cache review",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "qwen3-coder",
            "dir": "~/Code/atlas",
            "working_on": "the reverse index",
            "pending_permission": true,
            "activity_at": 1766350050
        }
    ])
}

pub(super) fn attention(s: &mut State) {
    let overview = open(s, true, Tab::Attention);
    overview.attention.source = Some("hub".into());
    overview.attention.rows = serde_json::from_value(conversations()).unwrap();
    overview.attention.load = Load::Ready;
}

fn groups() -> Value {
    json!({
        "groups": [
            {
                "name": "derby-build",
                "scope": "hub",
                "summary_preview": "Wire the Avenor surface into derbyd.",
                "summary_version": 4,
                "member_count": 3,
                "member_labels": ["derby", "horse", "mule"],
                "post_count": 17,
                "latest_seq": 17,
                "updated_at": 1766350000
            },
            {
                "name": "avenor-release",
                "scope": "hub",
                "summary_preview": "Cut the operator credential and the status feed into one release.",
                "summary_version": 2,
                "member_count": 2,
                "member_labels": ["derby", "jockey"],
                "post_count": 9,
                "latest_seq": 9,
                "updated_at": 1766330000
            },
            {
                "name": "nightly-watch",
                "scope": "hub",
                "summary_preview": "Nothing is pinned yet.",
                "summary_version": 1,
                "member_count": 1,
                "member_labels": ["horse"],
                "post_count": 2,
                "latest_seq": 2,
                "updated_at": 1766310000
            }
        ],
        "next_cursor": "bTIx",
        "has_more": false
    })
}

fn board(s: &mut State) -> &mut Groups {
    let overview = open(s, true, Tab::Groups);
    overview.groups = Groups {
        include_closed: false,
        items: serde_json::from_value(groups()["groups"].clone()).unwrap(),
        next_cursor: Some("bTIx".into()),
        cursor: None,
        load: Load::Ready,
        detail: None,
    };
    &mut overview.groups
}

pub(super) fn groups_list(s: &mut State) {
    board(s);
}

fn group_read() -> Value {
    json!({
        "name": "derby-build",
        "scope": "hub",
        "summary": "## Derby build\n\nWire the Avenor surface into `derbyd`.\n\n- schema and fixtures are in\n- the groups board posts through the operator token\n- the overview reads the hub every 15 s",
        "summary_version": 4,
        "summary_updated_by": "derby",
        "summary_updated_at": 1766350000,
        "created_at": 1766300000,
        "updated_at": 1766350000,
        "earliest_seq": 1,
        "latest_seq": 17,
        "members": [
            {
                "label": "derby",
                "node": "rocky",
                "repo": "derby",
                "status": "running",
                "model": "deepseek-v4.1-flash",
                "working_on": "the groups board",
                "pending_permission": false,
                "role": "operator",
                "joined_at": 1766300000,
                "live": true
            },
            {
                "label": "horse",
                "node": "rocky",
                "repo": "derby",
                "status": "running",
                "model": "deepseek-v4.1-flash",
                "working_on": "the overview screen",
                "pending_permission": false,
                "role": "member",
                "joined_at": 1766300100,
                "live": true
            },
            {
                "label": "mule",
                "node": "scenty",
                "repo": "derby",
                "status": "ended",
                "model": "claude-haiku-4.5",
                "working_on": "the config schema",
                "pending_permission": false,
                "role": "member",
                "joined_at": 1766300200,
                "live": false
            }
        ],
        "posts": [
            {"seq": 14, "at": 1766349800, "from_label": "horse", "from_node": "rocky", "body": "The overview reads `derby/avenor.conversations`; the board comes from the hub."},
            {"seq": 15, "at": 1766349900, "from_label": "mule", "from_node": "scenty", "body": "Schema fixtures match the hub's body for `groups`, `group_read` and `workflow_inspect`."},
            {"seq": 16, "at": 1766350000, "from_label": "derby", "from_node": "rocky", "body": "Writes go through the operator credential.\n\n```\ngroup_update · expected_version 4\n```"},
            {"seq": 17, "at": 1766350010, "from_label": "horse", "from_node": "rocky", "body": "Reading the supervisor sockets next."}
        ],
        "next_seq": 17,
        "has_more": false,
        "truncated": false
    })
}

fn detail(s: &mut State, operator: bool) -> &mut crate::overview::GroupDetail {
    let overview = open(s, operator, Tab::Groups);
    let read = serde_json::from_value(group_read()).expect("group read");
    let mut group = crate::overview::GroupDetail::new("derby-build".into());
    group.read = Some(read);
    group.posts = group
        .read
        .as_ref()
        .map(|read| read.posts.clone())
        .unwrap_or_default();
    group.latest = 17;
    group.load = Load::Ready;
    overview.groups.detail = Some(group);
    overview.groups.detail.as_mut().expect("group detail")
}

pub(super) fn group_detail(s: &mut State) {
    detail(s, true);
}

pub(super) fn group_conflict(s: &mut State) {
    let group = detail(s, true);
    group.begin_edit();
    if let Some(editing) = group.editing.as_mut() {
        editing.text = "## Derby build\n\nWire the Avenor surface into `derbyd`.\n\n- schema and fixtures are in\n- the groups board posts through the operator token\n- the workflows tab inspects the root".into();
        editing.focus = editing.text.len();
    }
    group.conflict = Some(Conflict {
        summary: "## Derby build\n\nWire the Avenor surface into `derbyd`.\n\n- schema and fixtures are in\n- the groups board posts through the operator token\n- overnight handoff at 06:00".into(),
        version: 5,
    });
}

pub(super) fn groups_readonly(s: &mut State) {
    detail(s, false);
}

fn workflows() -> Value {
    json!([
        {
            "workflow_id": "wf_01m9nexgexka2sc84pdd627skz",
            "template_id": "derby-release",
            "template_version": "3",
            "state": "active",
            "created_at": "2026-12-21T02:10:00Z",
            "updated_at": "2026-12-21T03:42:00Z",
            "node_counts": {"satisfied": 3, "running": 1, "pending": 2}
        },
        {
            "workflow_id": "wf_01m9nf7c4t2b8zq1xw6e0r5mna",
            "template_id": "nightly-watch",
            "template_version": "1",
            "state": "waiting",
            "created_at": "2026-12-20T22:00:00Z",
            "updated_at": "2026-12-21T01:15:00Z",
            "node_counts": {"satisfied": 2, "waiting": 1}
        },
        {
            "workflow_id": "wf_01m9n0aa5k7c3vd9ts4h2p8qre",
            "template_id": "cache-audit",
            "template_version": "2",
            "state": "done",
            "created_at": "2026-12-19T09:00:00Z",
            "updated_at": "2026-12-19T09:40:00Z",
            "node_counts": {"satisfied": 4}
        }
    ])
}

fn workflow_list(s: &mut State) -> &mut Workflows {
    let overview = open(s, true, Tab::Workflows);
    overview.workflows = Workflows {
        root: "~/.local/state/avenor/workflows".into(),
        available: true,
        items: serde_json::from_value(workflows()).unwrap(),
        load: Load::Ready,
        detail: None,
    };
    &mut overview.workflows
}

pub(super) fn workflows_list(s: &mut State) {
    workflow_list(s);
}

pub(super) fn workflow_detail(s: &mut State) {
    let list = workflow_list(s);
    let snapshot = json!({
        "workflow_id": "wf_01m9nexgexka2sc84pdd627skz",
        "instance_id": "wf_01m9nexgexka2sc84pdd627skz",
        "template_id": "derby-release",
        "template_version": "3",
        "revision": 7,
        "state": "active",
        "created_at": "2026-12-21T02:10:00Z",
        "updated_at": "2026-12-21T03:42:00Z",
        "nodes": [
            {"node_id": "schema", "state": "satisfied", "attempt_count": 1, "latest_attempt_state": "succeeded"},
            {"node_id": "derbyd", "state": "satisfied", "attempt_count": 2, "latest_attempt_state": "succeeded"},
            {"node_id": "overview", "state": "running", "attempt_count": 1, "latest_attempt_state": "running"},
            {"node_id": "handoff", "attempt_count": 0}
        ],
        "gates": [
            {"gate_id": "overnight-review", "activation_id": "act-3", "state": "pending"},
            {"gate_id": "merge", "activation_id": "act-1", "state": "satisfied", "outcome": "approved"}
        ]
    });
    let events = json!([
        {"sequence": 21, "kind": "node.started", "at": "2026-12-21T03:30:00Z", "node_id": "overview", "attempt_id": "a1"},
        {"sequence": 22, "kind": "gate.activated", "at": "2026-12-21T03:35:00Z", "detail": "overnight-review opened for act-3"},
        {"sequence": 23, "kind": "transition", "at": "2026-12-21T03:42:00Z", "node_id": "overview", "attempt_id": "a1", "detail": "tools/waiting -> derbyd/running"}
    ]);
    let mut detail = WorkflowDetail::new("wf_01m9nexgexka2sc84pdd627skz".into());
    detail.snapshot = Some(serde_json::from_value(snapshot).unwrap());
    detail.events = serde_json::from_value(events).unwrap();
    detail.latest = 23;
    detail.load = Load::Ready;
    list.detail = Some(detail);
}
