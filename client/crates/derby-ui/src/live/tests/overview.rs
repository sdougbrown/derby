use super::*;
use crate::overview::{Load, Tab};

fn conversations() -> Value {
    json!({
        "source": "hub",
        "conversations": [{
            "conversation_id": "conv-1",
            "label": "Avenor surface",
            "node": "rocky",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "horse",
            "dir": "/home/me/Code/derby",
            "working_on": "u4b wiring",
            "pending_permission": false,
            "activity_at": 1766350000,
        }],
    })
}

fn groups_page() -> Value {
    json!({
        "groups": [{
            "name": "derby-build",
            "scope": "hub",
            "summary_preview": "Wire the Avenor surface into derbyd.",
            "summary_version": 4,
            "member_count": 2,
            "member_labels": ["horse", "mule"],
            "post_count": 3,
            "latest_seq": 3,
            "updated_at": 1766350000,
        }],
        "next_cursor": "bTIx",
        "has_more": false,
    })
}

fn group_read() -> Value {
    json!({
        "name": "derby-build",
        "scope": "hub",
        "summary": "Wire the Avenor surface into derbyd.",
        "summary_version": 4,
        "summary_updated_by": "derby",
        "summary_updated_at": 1766350000,
        "created_at": 1766300000,
        "updated_at": 1766350000,
        "earliest_seq": 1,
        "latest_seq": 3,
        "members": [{
            "label": "horse",
            "node": "rocky",
            "repo": "derby",
            "status": "running",
            "model": "horse",
            "working_on": "u4b wiring",
            "pending_permission": false,
            "role": "member",
            "joined_at": 1766300000,
            "live": true,
        }],
        "posts": [
            {"seq": 1, "at": 1766350000, "from_label": "derby", "from_node": "rocky", "body": "Reading the supervisor sockets."},
            {"seq": 2, "at": 1766350010, "from_label": "horse", "from_node": "rocky", "body": "Schema first."},
            {"seq": 3, "at": 1766350020, "from_label": "mule", "from_node": "scenty", "body": "Fixtures next."}
        ],
        "next_seq": 3,
        "has_more": false,
        "truncated": false,
    })
}

fn element(ui: &Ui, key: &str) -> rune::ElementInfo {
    ui.elements()
        .into_iter()
        .find(|el| el.key.as_deref() == Some(key))
        .unwrap_or_else(|| panic!("missing {key}"))
}

fn open_overview(ui: &mut Ui, p: &Peer, operator: bool, workflows: bool) {
    open_avenor_with(ui, p, operator, workflows);
    ui.frame(1.);
    click(ui, "nav-overview");
    assert!(
        ui.state
            .model
            .overview()
            .is_some_and(|o| o.tab == Tab::Attention),
        "the overview screen is open"
    );
    let first = p.wait_pump(ui, "derby/avenor.conversations");
    p.answer(&first, conversations());
    ui.frame(2.);
}

/// The board's list read, answered, with one group on it.
fn open_board(ui: &mut Ui, p: &Peer, operator: bool) {
    open_overview(ui, p, operator, false);
    click(ui, "overview-tab-groups");
    let list = p.wait_for("derby/avenor.groups");
    assert_eq!(
        list["params"],
        json!({"scope":"hub","include_closed":false,"limit":50})
    );
    p.answer(&list, groups_page());
    ui.frame(2.);
    p.until(ui, |m| {
        m.overview()
            .is_some_and(|o| o.groups.load == Load::Ready && !o.groups.items.is_empty())
    });
}

fn open_detail(ui: &mut Ui, p: &Peer, operator: bool) {
    open_board(ui, p, operator);
    click(ui, "group-derby-build");
    let read = p.wait_for("derby/avenor.group_read");
    assert_eq!(
        read["params"],
        json!({"group":"derby-build","after_seq":0,"limit":50,"tail":true})
    );
    p.answer(&read, group_read());
    ui.frame(2.);
    p.until(ui, |m| {
        m.overview().is_some_and(|o| {
            o.groups
                .detail
                .as_ref()
                .is_some_and(|detail| detail.load == Load::Ready && !detail.posts.is_empty())
        })
    });
}

#[test]
fn incremental_post_reads_ask_after_the_last_seen_seq() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_detail(&mut ui, &p, true);
    let detail = ui
        .state
        .model
        .overview()
        .unwrap()
        .groups
        .detail
        .as_ref()
        .unwrap();
    assert_eq!(detail.latest, 3);
    assert_eq!(detail.posts.len(), 3);
    ui.frame(11.);
    let next = p.wait_for("derby/avenor.group_read");
    assert_eq!(
        next["params"],
        json!({"group":"derby-build","after_seq":3,"limit":50})
    );
    let mut page = group_read();
    page["posts"] = json!([
        {"seq": 4, "at": 1766350030, "from_label": "derby", "from_node": "rocky", "body": "Landed."}
    ]);
    page["latest_seq"] = json!(4);
    p.answer(&next, page);
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview().is_some_and(|o| {
            o.groups
                .detail
                .as_ref()
                .is_some_and(|detail| detail.posts.len() == 4 && detail.latest == 4)
        })
    });
    assert_eq!(
        ui.state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap()
            .posts[3]
            .body
            .to_string(),
        "Landed."
    );
    assert!(
        ui.accessibility_json().to_string().contains("Landed."),
        "a new post reaches the log"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn a_group_conflict_keeps_the_draft_and_exposes_both_choices() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_detail(&mut ui, &p, true);
    click(&mut ui, "group-edit");
    ui.update(|s, _| {
        if let Some(detail) = s.model.group_detail_mut() {
            let editing = detail.editing.as_mut().unwrap();
            editing.text = "Schema, methods and fixtures are in.".into();
            editing.focus = editing.text.len();
        }
    });
    ui.frame(1.);
    click(&mut ui, "group-save");
    let update = p.wait_for("derby/avenor.group_update");
    assert_eq!(
        update["params"],
        json!({
            "group": "derby-build",
            "summary": "Schema, methods and fixtures are in.",
            "expected_version": 4,
        })
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": update["id"],
        "error": {
            "code": -32000,
            "message": "summary version conflict",
            "data": {
                "code": "version_conflict",
                "detail": "{\"current_version\":5,\"current_summary\":\"Their newer summary.\"}",
            },
        },
    }));
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview().is_some_and(|o| {
            o.groups
                .detail
                .as_ref()
                .is_some_and(|detail| detail.conflict.is_some())
        })
    });
    let detail = ui
        .state
        .model
        .overview()
        .unwrap()
        .groups
        .detail
        .as_ref()
        .unwrap();
    assert_eq!(
        detail.editing.as_ref().map(|edit| edit.text.as_str()),
        Some("Schema, methods and fixtures are in."),
        "the draft survives the refusal"
    );
    assert_eq!(detail.conflict.as_ref().unwrap().version, 5);
    assert!(ui.find("group-conflict-use-theirs").is_some());
    assert!(ui.find("group-conflict-overwrite").is_some());
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("Their newer summary.")
    );
    click(&mut ui, "group-conflict-use-theirs");
    let detail = ui
        .state
        .model
        .overview()
        .unwrap()
        .groups
        .detail
        .as_ref()
        .unwrap();
    assert!(detail.conflict.is_none());
    assert!(detail.editing.is_none());
    assert_eq!(detail.summary(), Some("Their newer summary."));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn read_only_mode_disables_the_group_writes() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_detail(&mut ui, &p, false);
    assert!(ui.find("group-readonly").is_some());
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("Avenor operator token")
    );
    assert!(element(&ui, "group-edit").disabled);
    assert!(element(&ui, "group-send").disabled);
    assert!(element(&ui, "group-close").disabled);
    // Pressing a disabled control queues nothing.
    click(&mut ui, "group-edit");
    click(&mut ui, "group-target-horse");
    click(&mut ui, "group-notify-members");
    let detail = ui
        .state
        .model
        .overview()
        .unwrap()
        .groups
        .detail
        .as_ref()
        .unwrap();
    assert!(detail.editing.is_none());
    assert!(detail.notify_targets.is_empty());
    assert!(!detail.notify_members);
    assert!(!p.drain().iter().any(|msg| matches!(
        msg["method"].as_str(),
        Some("derby/avenor.group_update" | "derby/avenor.group_post" | "derby/avenor.group_close")
    )));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn showing_closed_groups_reads_the_list_again() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_board(&mut ui, &p, true);
    click(&mut ui, "groups-include-closed");
    let list = p.wait_for("derby/avenor.groups");
    assert_eq!(
        list["params"],
        json!({"scope":"hub","include_closed":true,"limit":50})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn the_attention_poll_stops_when_its_tab_is_hidden() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_overview(&mut ui, &p, false, false);
    let first = p.wait_pump(&mut ui, "derby/avenor.conversations");
    assert_eq!(first["params"], json!({}));
    p.answer(&first, conversations());
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview()
            .is_some_and(|o| o.attention.load == Load::Ready)
    });
    assert_eq!(
        ui.state
            .model
            .overview()
            .unwrap()
            .attention
            .rows
            .first()
            .map(|row| row.conversation_id.to_string()),
        Some("conv-1".into())
    );
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.conversations"),
        "a ready list does not read again before its timer"
    );
    ui.frame(20.);
    let second = p.wait_for("derby/avenor.conversations");
    p.answer(&second, conversations());
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview()
            .is_some_and(|o| o.attention.load == Load::Ready)
    });
    // Leave the board and the attention tab: only the visible tab may read.
    click(&mut ui, "overview-tab-groups");
    let _board = p.wait_for("derby/avenor.groups");
    ui.frame(1.);
    ui.update(|s, _| {
        if let Some(overview) = s.model.overview_mut() {
            overview.tab = Tab::Workflows;
        }
    });
    ui.frame(60.);
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.conversations"),
        "the attention poll stops with its tab"
    );
    ui.update(|s, _| {
        if let Some(overview) = s.model.overview_mut() {
            overview.tab = Tab::Attention;
        }
    });
    ui.frame(1.);
    p.wait_for("derby/avenor.conversations");
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn background_attention_poll_lights_the_dot_while_overview_is_closed() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize_avenor_with(false, false);
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| {
        m.avenor().is_some() && m.session("s").is_some()
    });
    assert!(ui.state.model.overview().is_none());

    ui.frame(35.);
    let request = p.wait_pump(&mut ui, "derby/avenor.conversations");
    assert_eq!(request["params"], json!({}));
    p.answer(
        &request,
        json!({
            "source": "hub",
            "conversations": [{
                "conversation_id": "conv-bg",
                "label": "Background ask",
                "node": "rocky",
                "kind": "poo",
                "status": "running",
                "backend": "poo",
                "model": "horse",
                "dir": "/srv/background",
                "working_on": "waiting in the background",
                "pending_permission": true,
                "activity_at": 1766350000
            }]
        }),
    );
    ui.frame(2.);
    p.until(&mut ui, |m| m.attention_waiting());
    ui.frame(1.);
    assert!(ui.find("nav-overview-attention").is_some());

    ui.set_live_visible(false);
    ui.frame(1.);
    ui.frame(35.);
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.conversations"),
        "a hidden window stops background attention polling"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn a_post_sends_notify_members_and_clears_the_composer() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_detail(&mut ui, &p, true);
    ui.update(|s, _| {
        if let Some(detail) = s.model.group_detail_mut() {
            detail.composer.text = "Status: fixtures next.".into();
            detail.composer.focus = detail.composer.text.len();
        }
    });
    ui.frame(1.);
    click(&mut ui, "group-notify-members");
    click(&mut ui, "group-send");
    let post = p.wait_for("derby/avenor.group_post");
    assert_eq!(
        post["params"],
        json!({"group":"derby-build","message":"Status: fixtures next.","notify_members":true})
    );
    let mut reply = group_read();
    reply["posts"] = json!([
        {"seq": 4, "at": 1766350030, "from_label": "derby", "from_node": "rocky", "body": "Status: fixtures next."}
    ]);
    reply["latest_seq"] = json!(4);
    p.answer(
        &post,
        json!({
            "group": reply,
            "post": {"seq": 4, "at": 1766350030, "from_label": "derby", "from_node": "rocky", "body": "Status: fixtures next."},
        }),
    );
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview().is_some_and(|o| {
            o.groups
                .detail
                .as_ref()
                .is_some_and(|detail| detail.composer.text.is_empty() && detail.latest == 4)
        })
    });
    // The write asks for what happened after it.
    let after = p.wait_for("derby/avenor.group_read");
    assert_eq!(
        after["params"],
        json!({"group":"derby-build","after_seq":4,"limit":50})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn a_post_targets_selected_members_without_notify_members() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_detail(&mut ui, &p, true);
    click(&mut ui, "group-target-horse");
    {
        let detail = ui
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        assert!(detail.notify_targets.contains("horse"));
        assert!(!detail.notify_members);
    }
    click(&mut ui, "group-notify-members");
    {
        let detail = ui
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        assert!(detail.notify_members);
        assert!(detail.notify_targets.is_empty());
    }
    click(&mut ui, "group-target-horse");
    ui.update(|s, _| {
        if let Some(detail) = s.model.group_detail_mut() {
            detail.composer.text = "Horse, check the fixtures.".into();
            detail.composer.focus = detail.composer.text.len();
        }
    });
    ui.frame(1.);
    click(&mut ui, "group-send");
    let post = p.wait_for("derby/avenor.group_post");
    assert_eq!(
        post["params"],
        json!({
            "group": "derby-build",
            "message": "Horse, check the fixtures.",
            "notify": ["horse"],
        })
    );
    assert!(post["params"].get("notify_members").is_none());
    let mut reply = group_read();
    reply["posts"] = json!([
        {"seq": 4, "at": 1766350030, "from_label": "derby", "from_node": "rocky", "body": "Horse, check the fixtures."}
    ]);
    reply["latest_seq"] = json!(4);
    p.answer(
        &post,
        json!({
            "group": reply,
            "post": {"seq": 4, "at": 1766350030, "from_label": "derby", "from_node": "rocky", "body": "Horse, check the fixtures."},
        }),
    );
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview().is_some_and(|o| {
            o.groups
                .detail
                .as_ref()
                .is_some_and(|detail| detail.composer.text.is_empty() && detail.latest == 4)
        })
    });
    let detail = ui
        .state
        .model
        .overview()
        .unwrap()
        .groups
        .detail
        .as_ref()
        .unwrap();
    assert!(detail.notify_targets.is_empty());
    let after = p.wait_for("derby/avenor.group_read");
    assert_eq!(
        after["params"],
        json!({"group":"derby-build","after_seq":4,"limit":50})
    );
    drop(ui);
    p.thread.join().unwrap();
}
fn workflows_page() -> Value {
    json!({
        "root": "/home/me/.local/state/avenor/workflows",
        "available": true,
        "workflows": [{
            "workflow_id": "wf_01abcdef",
            "template_id": "nightly",
            "template_version": "3",
            "state": "active",
            "created_at": "2026-12-01T09:00:00Z",
            "updated_at": "2026-12-02T12:00:00Z",
            "node_counts": {"satisfied": 1, "running": 1},
        }],
        "truncated": false,
    })
}

fn workflow_detail() -> Value {
    json!({
        "workflow_id": "wf_01abcdef",
        "instance_id": "wf_01abcdef",
        "template_id": "nightly",
        "template_version": "3",
        "revision": 4,
        "state": "active",
        "created_at": "2026-12-01T09:00:00Z",
        "updated_at": "2026-12-02T12:00:00Z",
        "nodes": [
            {"node_id": "start", "state": "satisfied", "attempt_count": 1, "latest_attempt_state": "succeeded"},
            {"node_id": "review", "attempt_count": 2, "latest_attempt_state": "running"},
        ],
        "gates": [{"gate_id": "approve", "activation_id": "act-1", "state": "pending"}],
    })
}

#[test]
fn the_workflows_tab_lists_and_inspects_read_only() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_overview(&mut ui, &p, true, true);
    click(&mut ui, "overview-tab-workflows");
    let list = p.wait_for("derby/avenor.workflows");
    assert_eq!(list["params"], json!({"limit":100}));
    p.answer(&list, workflows_page());
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview()
            .is_some_and(|o| o.workflows.load == Load::Ready && !o.workflows.items.is_empty())
    });
    assert!(ui.accessibility_json().to_string().contains("nightly@3"));
    click(&mut ui, "workflow-wf_01abcdef");
    let inspect = p.wait_pump(&mut ui, "derby/avenor.workflow_inspect");
    assert_eq!(inspect["params"], json!({"workflow_id":"wf_01abcdef"}));
    p.answer(&inspect, workflow_detail());
    let events = p.wait_pump(&mut ui, "derby/avenor.workflow_events");
    assert_eq!(
        events["params"],
        json!({"workflow_id":"wf_01abcdef","after_seq":0,"limit":50})
    );
    p.answer(
        &events,
        json!({
            "workflow_id": "wf_01abcdef",
            "events": [
                {"sequence": 3, "kind": "transition", "at": "2026-12-02T12:00:00Z", "node_id": "review", "attempt_id": "a2", "detail": "start -> review"}
            ],
            "latest_seq": 3,
            "has_more": false,
        }),
    );
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.overview().is_some_and(|o| {
            o.workflows
                .detail
                .as_ref()
                .is_some_and(|detail| detail.load == Load::Ready && detail.events.len() == 1)
        })
    });
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("start -> review")
    );
    assert!(ui.find("workflow-gate-approve").is_some());
    // Read-only: no write control on the panel.
    assert!(ui.find("group-send").is_none() && ui.find("workflow-save").is_none());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn a_host_without_the_workflow_capability_says_so_and_reads_nothing() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_overview(&mut ui, &p, true, false);
    click(&mut ui, "overview-tab-workflows");
    ui.frame(2.);
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("No workflow root is configured")
    );
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.workflows"),
        "no read without the capability"
    );
    drop(ui);
    p.thread.join().unwrap();
}
