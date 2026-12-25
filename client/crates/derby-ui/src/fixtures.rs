mod git;
mod overview;
mod source;
mod work;
use crate::work::Tab;
use crate::{
    State,
    draft::{self, Attachment, Refusal, Status, Upload},
    model::*,
    transcript::*,
};

fn session(id: &str, title: &str, project: Option<&str>) -> Session {
    Session {
        id: id.into(),
        title: title.into(),
        project_id: project.map(String::from),
        harness: None,
        placement: None,
        room_id: None,
        can_fork: true,
        working_dir: project.map_or_else(|| "-".into(), |name| format!("~/Code/{name}")),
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
    }
}

pub fn projects() -> Model {
    let projects = ["atlas", "quarry", "tide"].map(|name| Project {
        id: name.into(),
        name: name.into(),
        path: format!("~/Code/{name}"),
        work: work::project(name),
    });
    let sessions = vec![
        session("a", "Index the route table", Some("atlas")),
        session("b", "Review cache invalidation", Some("atlas")),
        session("c", "Update the setup guide", Some("atlas")),
        session("d", "Trace a flaky migration", Some("quarry")),
        session("e", "Extract the SQL parser", Some("quarry")),
        session("f", "Compare tide forecasts", Some("tide")),
        session("g", "Check shell startup time", None),
        session("h", "Triage build warnings", None),
    ];
    Model::load(projects.into(), sessions, Default::default())
}

fn selected(s: &mut State) {
    s.model.dispatch(Action::Select("b".into()));
}

fn agy_caps() -> derby_wire::derby::SessionCapsResult {
    derby_wire::derby::SessionCapsResult {
        attachments: false,
        configure_model: false,
        fork: false,
        interrupt: true,
        steer: false,
        subthreads: false,
    }
}

fn new_session_harness(s: &mut State) {
    s.model.harness = Some(derby_wire::HarnessCapability {
        version: 1,
        harnesses: vec!["agy".into()],
        models: true,
        usage: true,
    });
    s.model.new_harness = "agy".into();
}

fn placement_node_info(stale: bool) -> derby_state::NodeInfoState {
    node_info_with_placements(
        serde_json::json!([
            {"id": "sandbox", "description": "Paddock sandbox", "paddock": true},
            {"id": "plain", "description": "Plain wrapper", "paddock": false}
        ]),
        stale,
    )
}

fn node_info_with_placements(
    placements: serde_json::Value,
    stale: bool,
) -> derby_state::NodeInfoState {
    let mut info = serde_json::json!({
        "node": {
            "hostname": "rocky",
            "os": "linux",
            "arch": "amd64",
            "derbyd_version": "1.2.3"
        },
        "harnesses": [
            {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
            {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"}
        ],
        "avenor": {"detected": true, "version": "v0.59.0"},
        "paddock": {"detected": true, "version": "0.4.0"},
        "placements": placements,
        "probed_at": "2026-12-22T12:00:00Z"
    });
    if stale {
        info["placements_stale"] = true.into();
    }
    derby_state::NodeInfoState::Ready(Box::new(
        serde_json::from_value(info).expect("node fixture"),
    ))
}

fn new_session_placement(s: &mut State) {
    new_session_harness(s);
    s.model.node_info = Some(placement_node_info(false));
}

fn new_session_placement_stale(s: &mut State) {
    new_session_harness(s);
    s.model.node_info = Some(placement_node_info(true));
}

fn new_session_empty_placements(s: &mut State) {
    new_session_harness(s);
    s.model.node_info = Some(node_info_with_placements(serde_json::json!([]), false));
}

fn agy_composer(s: &mut State) {
    selected(s);
    s.model
        .set_session_harness("b", Some(derby_wire::derby::HarnessName::Agy));
    s.model.caps = Some(agy_caps());
    let d = s.model.draft_mut("b").unwrap();
    d.edit = rune::TextEdit::new("Keep unchanged routes warm.");
}

fn sidebar_harness(s: &mut State) {
    s.model
        .set_session_harness("a", Some(derby_wire::derby::HarnessName::Agy));
}

fn sidebar_harness_placement(s: &mut State) {
    sidebar_harness(s);
    s.model.set_session_placement("a", Some("sandbox".into()));
}

/// The pre-session poo model catalog used by fixture scenes and tests.
pub(crate) fn poo_models() -> Vec<derby_wire::poo::ModelInfo> {
    serde_json::from_value(serde_json::json!([
        {
            "name": "claude-sonnet",
            "model_id": "claude-sonnet",
            "api": "messages",
            "ops": ["chat"],
            "inputs": ["text", "image"],
            "context_limit": 200000,
            "reasoning_levels": ["minimal", "low", "medium", "high"]
        },
        {
            "name": "deepseek-v4",
            "model_id": "deepseek-v4",
            "api": "chat_completions",
            "ops": ["chat"],
            "inputs": ["text"],
            "context_limit": 128000,
            "reasoning_levels": ["low", "medium", "high"]
        },
        {
            "name": "deepseek-v4.1-flash",
            "model_id": "deepseek-v4.1-flash",
            "api": "chat_completions",
            "ops": ["chat"],
            "inputs": ["text"],
            "context_limit": 128000,
            "reasoning_levels": ["low", "medium", "high"]
        },
        {
            "name": "gemini-flash",
            "model_id": "gemini-flash",
            "api": "generate_content",
            "ops": ["chat"],
            "inputs": ["text", "image"],
            "context_limit": 1000000
        },
        {
            "name": "gemini-pro",
            "model_id": "gemini-pro",
            "api": "generate_content",
            "ops": ["chat"],
            "inputs": ["text", "image"],
            "context_limit": 1000000,
            "reasoning_levels": ["low", "medium", "high"]
        },
        {
            "name": "gpt-5",
            "model_id": "gpt-5",
            "api": "responses",
            "ops": ["chat"],
            "inputs": ["text", "image"],
            "context_limit": 200000,
            "reasoning_levels": ["minimal", "low", "medium", "high"]
        },
        {
            "name": "embed-small",
            "model_id": "embed-small",
            "api": "embeddings",
            "ops": ["embed"],
            "inputs": ["text"],
            "context_limit": 8192
        }
    ]))
    .expect("poo model fixture")
}

pub fn settings() -> crate::settings::Settings {
    use crate::settings::{FormField, Settings, Values};
    let catalog = [
        ("claude-sonnet", "chat"),
        ("deepseek-v4", "chat"),
        ("deepseek-v4.1-flash", "chat"),
        ("embed-small", "embed"),
        ("gemini-flash", "chat"),
        ("gemini-pro", "chat"),
        ("gpt-5", "chat"),
        ("gpt-5-mini", "chat"),
        ("llama-4", "chat"),
        ("mistral-large", "chat"),
        ("qwen-coder", "chat"),
        ("qwen-plus", "chat"),
    ];
    let chat = catalog
        .iter()
        .filter_map(|&(name, op)| (op == "chat").then_some(name))
        .collect::<Vec<_>>();
    Settings::new(
        vec![
            FormField::select("models.chat", "Chat model", &chat),
            FormField::select("reasoning", "Reasoning", &["low", "medium", "high"]),
        ],
        Values {
            chat_model: Some("deepseek-v4".into()),
            reasoning: Some("low".into()),
        },
    )
}

fn transcript<'a>(s: &'a mut State, prompt: &str) -> &'a mut Transcript {
    selected(s);
    let t = s.model.transcript_mut("b").unwrap();
    t.entries.push(Entry::User(prompt.into()));
    t
}

fn tool(handle: &str, tool: &str, summary: &str, arguments: &str) -> ToolCall {
    ToolCall {
        run_id: "cache-review".into(),
        handle: handle.into(),
        tool: tool.into(),
        summary: summary.into(),
        arguments: arguments.into(),
        result: None,
        disclosure: Default::default(),
    }
}

fn permission(s: &mut State) {
    let t = transcript(s, "Check that the cache survives a restart.");
    t.append("The unit tests pass. I’ll run the restart test against a temporary database.");
    t.finish();
    let call = tool(
        "call-4",
        "bash",
        "Run the cache restart test",
        r#"{
  "command": "cargo test --test cache restart",
  "description": "Run the cache restart test",
  "workdir": "~/Code/atlas"
}"#,
    );
    let ask = Ask {
        ask_id: "ask:cache/04".into(),
        run_id: call.run_id.clone(),
        tool: call.tool.clone(),
        summary: call.summary.clone(),
        related_handle: Some(call.handle.clone()),
        disclosure: Disclosure {
            expanded: true,
            more: false,
        },
    };
    t.entries.push(Entry::Tool(call));
    t.open(ask);
}

fn preview(s: &mut State) {
    // A cache-hit heat map. Only the preview store holds decoded pixels.
    let mut rgba = vec![];
    for y in 0..132 {
        for x in 0..384 {
            let score = ((x / 12 * 7 + y / 12 * 23) % 11) as u8;
            let color = if x % 12 < 2 || y % 12 < 2 {
                [32, 43, 53, 255]
            } else if (14..17).contains(&(x / 12)) {
                [52, 69, 81, 255]
            } else {
                [68 + score * 6, 121 + score * 9, 142 + score * 7, 255]
            };
            rgba.extend(color);
        }
    }
    s.previews
        .insert("hits".into(), rune::Pixels::from_rgba(384, 132, rgba));
}

fn rich(s: &mut State) {
    preview(s);
    let t = transcript(s, "Why do reads slow down after the nightly import?");
    t.append("## Cache invalidation\n\nThe importer calls `clear()` after every batch. That drops **all** routes, including the ones that didn’t change. The dark band shows the resulting gap in cache hits.\n\n```rust\nfn invalidate(cache: &mut Cache, route: &str) {\n    cache.remove(route);\n}\n```\n\n> Keep unaffected routes warm.\n\n- Collect changed keys during the import.\n- Invalidate them after the transaction commits.");
    t.finish();
    t.entries
        .push(Entry::Attachment(AttachmentMetadata::Complete {
            hash: "hits".into(),
            media_type: "image/png".into(),
            size: 3650,
        }));
}

fn image(local: &str, size_bytes: u64, upload: Upload) -> Attachment {
    Attachment {
        local_id: local.into(),
        filename: format!("{local}.png"),
        size_bytes,
        upload,
    }
}

fn typing(s: &mut State, working: bool) -> &mut draft::Draft {
    let t = transcript(s, "What happens to the cache after an import?");
    t.append("The importer clears the entire route cache after each batch. Even unchanged routes have to be fetched again.");
    if !working {
        t.finish();
    }
    let d = s.model.draft_mut("b").unwrap();
    d.edit = rune::TextEdit::new(
        "Keep unchanged routes warm.\nCheck the hit rate before and after the next import.",
    );
    d
}

fn with_image(s: &mut State) -> &mut draft::Draft {
    preview(s);
    let d = typing(s, false);
    d.attachments.push(image(
        "hits",
        3650,
        Upload::Ready {
            blob_id: "upl_0123456789abcdef".into(),
        },
    ));
    d
}

fn attachments(s: &mut State) {
    with_image(s).attachments.extend([
        image("routes", 32890, Upload::Uploading),
        image("map", 10312, Upload::NeedsReupload),
    ]);
}

fn menu(s: &mut State) {
    selected(s);
    s.menu_anchor = Some("session-actions".into());
}

fn skills() -> Vec<crate::completion::Skill> {
    vec![
        crate::completion::Skill {
            name: "release-checklist".into(),
            description: "Run the release checklist.".into(),
        },
        crate::completion::Skill {
            name: "force-tags".into(),
            description: "Rewrite the release tags.".into(),
        },
    ]
}

fn skill_draft(s: &mut State) {
    selected(s);
    s.model.skills = skills();
    let d = s.model.draft_mut("b").unwrap();
    d.edit = rune::TextEdit::new("/re");
    d.edit.focused = true;
}

fn skills_working(s: &mut State) {
    let d = typing(s, true);
    d.edit = rune::TextEdit::new("/re");
    d.edit.focused = true;
    s.model.skills = skills();
}

fn pasted_draft(s: &mut State) {
    selected(s);
    let d = s.model.draft_mut("b").unwrap();
    d.edit = rune::TextEdit::new("Keep unchanged routes warm.\n");
    d.paste("first\nsecond\nthird");
}

fn model_picker(s: &mut State) {
    selected(s);
    s.model
        .settings_mut("b")
        .unwrap()
        .open(crate::settings::Field::ChatModel, "");
}

fn effort_popover(s: &mut State) {
    selected(s);
    s.model
        .settings_mut("b")
        .unwrap()
        .open(crate::settings::Field::Reasoning, "");
}

fn run_row(
    runtime_id: &str,
    label: &str,
    agent: &str,
    model: &str,
    state: RunState,
    depth: usize,
    current_tool: Option<&str>,
) -> RunRow {
    RunRow {
        runtime_id: runtime_id.into(),
        label: label.into(),
        agent: agent.into(),
        model: model.into(),
        state,
        latest_seq: 0,
        usage: Some(RunUsage {
            input: 48_210,
            output: 9_640,
            total: 57_850,
        }),
        current_tool: current_tool.map(String::from),
        depth,
        inspectable: true,
    }
}

fn avenor_runs(s: &mut State) {
    let t = transcript(s, "Split the cache work across two children.");
    t.append("Both children report back here. One is waiting on a database restart.");
    t.finish();
    t.entries.extend([
        Entry::Run(run_row(
            "rt-audit",
            "Cache audit",
            "horse",
            "deepseek/deepseek-v4.1-flash",
            RunState::Working,
            0,
            Some("bash · cargo test cache"),
        )),
        Entry::Run(run_row(
            "rt-storage",
            "Storage audit",
            "mule",
            "anthropic/claude-haiku-4.5",
            RunState::Permission,
            1,
            None,
        )),
        Entry::Run(run_row(
            "rt-schema",
            "Schema diff",
            "donkey",
            "qwen/qwen3-coder",
            RunState::Working,
            2,
            Some("read · src/cache.rs"),
        )),
        Entry::RunGroup {
            parent: "rt-audit".into(),
            rows: vec![
                run_row(
                    "rt-routes",
                    "Route comparison",
                    "mule",
                    "anthropic/claude-haiku-4.5",
                    RunState::Done,
                    1,
                    None,
                ),
                run_row(
                    "rt-import",
                    "Importer check",
                    "mule",
                    "anthropic/claude-haiku-4.5",
                    RunState::Done,
                    2,
                    None,
                ),
            ],
            disclosure: Default::default(),
        },
    ]);
}

fn run_inspector(s: &mut State) {
    avenor_runs(s);
    let events = serde_json::json!([
        {"seq": 1, "ts": 1766300000, "event": "agent.status", "summary": "working"},
        {"seq": 2, "ts": 1766300001, "event": "agent.message_chunk", "summary": "Both indexes share the route table. I'll diff them before touching the importer."},
        {"seq": 3, "ts": 1766300002, "event": "tool.call", "summary": "Inspect the route cache", "tool_call_id": "call-1", "status": "running"},
        {"seq": 4, "ts": 1766300003, "event": "tool.call_update", "summary": "call-1 · completed", "tool_call_id": "call-1", "status": "completed"},
        {"seq": 5, "ts": 1766300004, "event": "agent.thought_chunk", "summary": "The reverse index depends on the path, so it is the one to invalidate."},
        {"seq": 6, "ts": 1766300005, "event": "permission.request", "summary": "Run the cache restart test against the temporary database? · bash"},
        {"seq": 7, "ts": 1766300006, "event": "tool.call", "summary": "Run the cache restart test", "tool_call_id": "call-2", "status": "completed"},
        {"seq": 8, "ts": 1766300007, "event": "agent.message_chunk", "summary": "The restart test passes; only the reverse index stayed stale."},
        {"seq": 9, "ts": 1766300008, "event": "session.end", "summary": "done"}
    ]);
    let mut row = run_row(
        "rt-audit",
        "Cache audit",
        "horse",
        "deepseek/deepseek-v4.1-flash",
        RunState::Done,
        0,
        None,
    );
    row.latest_seq = 9;
    s.model.runs = crate::live::run::seeded(
        "b",
        row,
        events,
        Some(
            "## Cache audit\n\n- 12 routes checked\n- 1 stale path: `/old`\n- restart test **passes**\n\nOnly the reverse index needed invalidation.",
        ),
    );
}

fn silks(s: &mut State) {
    selected(s);
    s.model.dispatch(Action::OpenNodes);
}

#[cfg(not(target_arch = "wasm32"))]
pub(crate) fn shared_projects() -> Model {
    Model::load(
        vec![projects().project(Some("atlas")).unwrap().clone()],
        vec![
            session("a", "Index the route table", Some("atlas")),
            session("b", "Review cache invalidation", Some("atlas")),
            session("g", "Check shell startup time", None),
        ],
        Default::default(),
    )
}

fn ready_harness_models(
    harness: &str,
    models: serde_json::Value,
) -> derby_state::HarnessModelsState {
    derby_state::HarnessModelsState::Ready(Box::new(
        serde_json::from_value(serde_json::json!({
            "harness": harness,
            "models": models,
            "probed_at": "2026-12-24T12:00:00Z"
        }))
        .expect("harness models fixture"),
    ))
}

/// A populated Avenor harness fixture for headless UI tests.
pub fn harness_scene(s: &mut State) {
    let mut model = projects();
    model.room = Some(derby_wire::RoomCapability { version: 1 });
    model.harness = Some(derby_wire::HarnessCapability {
        version: 1,
        harnesses: vec!["agy".into(), "claude".into(), "codex".into()],
        models: true,
        usage: true,
    });
    model.harness_models = std::collections::BTreeMap::from([
        (
            "agy".into(),
            ready_harness_models(
                "agy",
                serde_json::json!([
                    {"id": "gemini-4-neon-high", "label": "Gemini 4 Neon (High)"}
                ]),
            ),
        ),
        (
            "claude".into(),
            ready_harness_models(
                "claude",
                serde_json::json!([
                    {"id": "sonnet", "label": "Sonnet"},
                    {"id": "opus", "label": "Opus"},
                    {"id": "haiku", "label": "Haiku"},
                    {"id": "opusplan", "label": "Opus Plan"}
                ]),
            ),
        ),
        (
            "codex".into(),
            ready_harness_models("codex", serde_json::json!([])),
        ),
    ]);
    model.harness_usage = Some(derby_state::HarnessUsageState::Ready(Box::new(
        serde_json::from_value(serde_json::json!({
            "harness": "agy",
            "groups": [{
                "name": "Gemini Models",
                "buckets": [{
                    "id": "gemini-weekly",
                    "name": "Weekly Limit Remaining",
                    "window": "weekly",
                    "remaining_fraction": 0.5,
                    "reset_time": "2026-12-25T05:18:40Z"
                }]
            }],
            "probed_at": "2026-12-24T12:00:00Z"
        }))
        .expect("harness usage fixture"),
    )));
    model.node_info = Some(placement_node_info(false));
    model.set_session_harness("a", Some(derby_wire::derby::HarnessName::Claude));
    model.set_session_harness("b", Some(derby_wire::derby::HarnessName::Codex));
    s.model = model;
}

/// A populated room fixture for headless UI tests and fixture browsing.
pub fn room_scene(s: &mut State) {
    const ROOM_ID: &str = "rm-01ARZ3NDEKTSV4RRFFQ69G5FA0";
    let projects = projects().projects().cloned().collect::<Vec<_>>();
    let mut alpha = session("room-alpha", "alpha", Some("atlas"));
    alpha.room_id = Some(ROOM_ID.into());
    let mut beta = session("room-beta", "beta", Some("atlas"));
    beta.room_id = Some(ROOM_ID.into());
    let sessions = vec![
        session("a", "Index the route table", Some("atlas")),
        session("b", "Review cache invalidation", Some("atlas")),
        session("c", "Update the setup guide", Some("atlas")),
        session("d", "Trace a flaky migration", Some("quarry")),
        session("g", "Check shell startup time", None),
        alpha,
        beta,
    ];
    let mut model = Model::load(projects, sessions, Default::default());
    model.room = Some(derby_wire::RoomCapability { version: 1 });
    model.harness = Some(derby_wire::HarnessCapability {
        version: 1,
        harnesses: vec!["agy".into(), "claude".into(), "codex".into()],
        models: true,
        usage: true,
    });
    model.harness_models = std::collections::BTreeMap::from([
        (
            "agy".into(),
            ready_harness_models(
                "agy",
                serde_json::json!([
                    {"id": "gemini-4-neon-high", "label": "Gemini 4 Neon (High)"}
                ]),
            ),
        ),
        (
            "claude".into(),
            ready_harness_models(
                "claude",
                serde_json::json!([
                    {"id": "sonnet", "label": "Sonnet"},
                    {"id": "opus", "label": "Opus"},
                    {"id": "haiku", "label": "Haiku"},
                    {"id": "opusplan", "label": "Opus Plan"}
                ]),
            ),
        ),
        (
            "codex".into(),
            ready_harness_models("codex", serde_json::json!([])),
        ),
    ]);
    model.node_info = Some(placement_node_info(false));
    let heads = serde_json::json!([
        {
            "name": "alpha",
            "session_id": "room-alpha",
            "harness": "poo",
            "model": "deepseek-v4",
            "role": "implementer",
            "status": "working",
            "steer": true,
            "active_tool": "bash"
        },
        {
            "name": "beta",
            "session_id": "room-beta",
            "harness": "agy",
            "model": "gemini-4-neon-high",
            "role": "reviewer",
            "status": "waiting"
        }
    ]);
    let detail: derby_wire::derby::RoomDetail = serde_json::from_value(serde_json::json!({
        "room_id": ROOM_ID,
        "name": "Rollout room",
        "project_id": "atlas",
        "working_dir": "~/Code/atlas",
        "max_depth": 2,
        "max_auto": 6,
        "parallel_fanout": false,
        "heads": heads,
        "turn_active": true,
        "active_heads": ["alpha"],
        "pending_asks": [{
            "head": "beta",
            "session_id": "room-beta",
            "ask_id": "ask-1",
            "tool": "bash",
            "summary": "Run the test suite"
        }],
        "created_at": "2026-12-24T12:00:00Z",
        "updated_at": "2026-12-24T12:00:00Z"
    }))
    .expect("room detail fixture");
    let summary: derby_wire::derby::RoomSummary = serde_json::from_value(serde_json::json!({
        "room_id": ROOM_ID,
        "name": "Rollout room",
        "project_id": "atlas",
        "working_dir": "~/Code/atlas",
        "head_count": 2,
        "heads": heads,
        "turn_active": true,
        "pending_permissions": 1,
        "created_at": "2026-12-24T12:00:00Z",
        "updated_at": "2026-12-24T12:00:00Z"
    }))
    .expect("room summary fixture");
    let events = [
        serde_json::json!({
            "id": "ev_1",
            "seq": 1,
            "at": "2026-12-24T12:00:00Z",
            "author": "human",
            "kind": "human_input",
            "body": "Plan the rollout for the new cache.",
            "depth": 0
        }),
        serde_json::json!({
            "id": "ev_2",
            "seq": 2,
            "at": "2026-12-24T12:01:00Z",
            "author": "alpha",
            "kind": "head_output",
            "body": "I’ll inspect the build first.",
            "depth": 0
        }),
        serde_json::json!({
            "id": "ev_3",
            "seq": 3,
            "at": "2026-12-24T12:02:00Z",
            "author": "room",
            "kind": "governor",
            "body": "Round 1: <|room: ask-peer|> @beta please review the plan.",
            "depth": 1,
            "mode": "react",
            "targets": ["beta"]
        }),
        serde_json::json!({
            "id": "ev_4",
            "seq": 4,
            "at": "2026-12-24T12:03:00Z",
            "author": "room",
            "kind": "system",
            "body": "<|room: pass|>",
            "depth": 1,
            "mode": "answer"
        }),
    ]
    .into_iter()
    .map(|value| serde_json::from_value(value).expect("room event fixture"))
    .collect::<Vec<derby_wire::derby::RoomEvent>>();
    let mut streams = std::collections::BTreeMap::new();
    streams.insert(
        "alpha".into(),
        derby_state::RoomHeadStream {
            streaming: true,
            text: "Running the test suite…".into(),
            active_tool: Some("bash".into()),
            tool_status: Some("running".into()),
        },
    );
    model.room_catalog = derby_state::RoomCatalogState::Ready(vec![summary]);
    model.watched_room = Some(derby_state::WatchedRoom {
        detail,
        events,
        next_seq: 4,
        has_more: false,
        streams,
        sending: false,
        error: None,
    });
    model.open_fixture_room(ROOM_ID);
    s.model = model;
}

pub type Scene = (&'static str, fn(&mut State));
pub const SCENES: &[Scene] = &[
    #[cfg(not(target_arch = "wasm32"))]
    ("launch-chooser", crate::launch::chooser_scene),
    #[cfg(not(target_arch = "wasm32"))]
    ("phone-launch-chooser", |s| {
        crate::launch::chooser_scene(s);
        s.capture_safe_area = Some([47.0, 0.0, 34.0, 0.0]);
    }),
    #[cfg(not(target_arch = "wasm32"))]
    ("launch-remote", crate::launch::remote_scene),
    #[cfg(not(target_arch = "wasm32"))]
    ("launch-working", crate::launch::working_scene),
    #[cfg(not(target_arch = "wasm32"))]
    ("host-menu", |s| {
        selected(s);
        crate::launch::menu_scene(s);
        s.model.dispatch(Action::OpenNodes);
    }),
    #[cfg(not(target_arch = "wasm32"))]
    ("tablet-launch-node", crate::launch::node_scene),
    #[cfg(not(target_arch = "wasm32"))]
    ("hosts-unified", |s| crate::launch::hosts_scene(s, false)),
    #[cfg(not(target_arch = "wasm32"))]
    ("phone-hosts-unified", |s| {
        crate::launch::hosts_scene(s, false);
        s.drawer = true;
    }),
    #[cfg(not(target_arch = "wasm32"))]
    ("hosts-new-choice", |s| crate::launch::hosts_scene(s, true)),
    ("new-session-harness", new_session_harness),
    ("new-session-placement", new_session_placement),
    ("new-session-placement-stale", new_session_placement_stale),
    ("new-session-empty-placements", new_session_empty_placements),
    ("agy-composer", agy_composer),
    ("room-session", room_scene),
    ("sidebar-harness", sidebar_harness),
    ("sidebar-harness-placement", sidebar_harness_placement),
    ("model-picker", model_picker),
    ("model-picker-filtered", |s| {
        selected(s);
        s.model
            .settings_mut("b")
            .unwrap()
            .open(crate::settings::Field::ChatModel, "ds");
    }),
    ("model-picker-error", |s| {
        use crate::settings::{Field, SettingsError};
        model_picker(s);
        let form = s.model.settings_mut("b").unwrap();
        form.choose("b".into(), Field::ChatModel, "claude-sonnet");
        form.submitted(Err(SettingsError::Field {
            field: Field::ChatModel,
            message: "\"claude-sonnet\" is no chat model of the catalog's".into(),
        }));
    }),
    ("phone-model-picker", model_picker),
    ("effort-popover", effort_popover),
    ("phone-effort-popover", effort_popover),
    ("work-git-status", git::status),
    ("work-git-diff", git::diff),
    ("work-git-branches", git::branches),
    ("work-git-log", git::log),
    ("work-git-clean", git::clean),
    ("phone-work-git-status", git::status),
    ("phone-work-git-diff", git::diff),
    ("work-source", source::browse),
    ("phone-work-source", source::browse),
    ("work-source-search", source::search),
    ("work-editor", source::dirty),
    ("work-editor-stale", source::stale),
    ("phone-editor-stale", source::stale),
    ("work-source-truncated", source::truncated),
    ("work-overview", |s| {
        work::open(s, Tab::Overview);
    }),
    ("work-ledger", |s| {
        work::open(s, Tab::Ledger);
    }),
    ("work-ledger-detail", |s| {
        let w = work::open(s, Tab::Ledger);
        w.date = Some(w.ledger.items[0].date);
    }),
    ("work-ledger-error", work::unavailable),
    ("work-tasks", |s| {
        work::open(s, Tab::Tasks);
    }),
    ("work-automations", |s| {
        work::open(s, Tab::Automations);
    }),
    ("phone-work-overview", |s| {
        work::open(s, Tab::Overview);
    }),
    ("phone-work-ledger", |s| {
        work::open(s, Tab::Ledger);
    }),
    ("phone-project-menu", |s| {
        work::open(s, Tab::Overview);
        s.menu_anchor = Some("project-actions-atlas".into());
    }),
    ("tablet-work-tasks", |s| {
        work::open(s, Tab::Tasks);
    }),
    ("phone-sidebar-drawer", |s| {
        rich(s);
        s.drawer = true;
    }),
    ("phone-sidebar-empty", |s| {
        s.model = Model::load(vec![], vec![], Default::default());
        s.drawer = true;
    }),
    ("phone-transcript-permission-ask", permission),
    ("phone-transcript-rich", rich),
    ("phone-composer-attachments", |s| {
        attachments(s);
        s.capture_safe_area = Some([47.0, 0.0, 34.0, 0.0]);
    }),
    ("phone-silks", silks),
    ("phone-menu-open", menu),
    ("phone-landscape-composer", |s| {
        typing(s, true);
        s.capture_safe_area = Some([0.0, 44.0, 21.0, 44.0]);
    }),
    ("tablet-transcript", rich),
    ("composer-idle", |s| {
        s.model = Model::load(
            s.model.projects().cloned().collect(),
            vec![],
            Default::default(),
        );
    }),
    ("composer-completion", skill_draft),
    ("composer-completion-working", skills_working),
    ("composer-pasted", pasted_draft),
    ("composer-typing", |s| {
        typing(s, false).edit.focused = true;
    }),
    ("composer-working", |s| {
        typing(s, true);
    }),
    ("composer-attachments", attachments),
    ("composer-failures", |s| {
        typing(s, false).attachments.extend([
            image("graph", 27010, Upload::Failed),
            image("timing", 17732, Upload::Unsupported),
        ]);
    }),
    ("composer-refused", |s| {
        with_image(s).update(Status::Refused(Refusal::UnsupportedAttachment));
    }),
    ("composer-uncertain", |s| {
        with_image(s).update(Status::Uncertain {
            submission_id: "cache-check".into(),
            resolution: draft::Resolution::Unknown,
        });
    }),
    ("transcript-streaming", |s| {
        let t = transcript(s, "Which cache entries can we keep after a route changes?");
        t.entries.push(Entry::reasoning(
            "The route cache has two indexes; let me check which one depends on the path.",
            false,
        ));
        t.append("The cache has two indexes. **Route IDs** are stable across edits, but the reverse index depends on the path.\n\n");
        t.append("I’m checking where `update_route` invalidates the old path and whether");
    }),
    ("transcript-rich", rich),
    ("transcript-tools", |s| {
        let t = transcript(s, "Reproduce the stale route after an import.");
        let mut read = tool(
            "call-1",
            "read",
            "Inspect the route cache",
            r#"{"path":"src/cache.rs"}"#,
        );
        read.result = Some(Ok("struct Cache { routes: HashMap<String, Route> }".into()));
        let mut test = tool(
            "call-2",
            "bash",
            "Run the cache tests",
            r#"{"command":"cargo test cache"}"#,
        );
        test.result = Some(Err("\x1b[31mtest cache::refresh ... FAILED\x1b[0m\n\nassertion failed at src/cache.rs:87\n  left:  \"/old\"\n  right: \"/new\"\n\nfailures: cache::refresh\nexit status 101".into()));
        test.disclosure.expanded = true;
        t.entries.extend([
            Entry::Tool(read),
            Entry::Tool(test),
            Entry::Tool(tool(
                "call-3",
                "grep",
                "Find callers of refresh",
                r#"{"pattern":"refresh"}"#,
            )),
        ]);
    }),
    ("transcript-code", |s| {
        let t = transcript(s, "Inspect the route table.");
        let mut python = tool(
            "call-1",
            "bash",
            "Inspect the route table",
            r#"{"command":"python3 - <<'PY'\nimport json\nprint(json.dumps({\"ok\": True}))\nPY","description":"Inspect the route table"}"#,
        );
        python.result = Some(Ok("{\"ok\": true}".into()));
        python.disclosure.expanded = true;
        let mut script = tool(
            "call-2",
            "codemode",
            "1 line of script",
            r#"{"script":"const rows = await tools.grep({ pattern: \"route\" });\nprint(rows);"}"#,
        );
        script.result = Some(Ok("2 matches".into()));
        script.disclosure.expanded = true;
        t.entries.extend([Entry::Tool(python), Entry::Tool(script)]);
    }),
    ("transcript-permission-ask", permission),
    ("transcript-permission-retired", |s| {
        permission(s);
        s.model
            .transcript_mut("b")
            .unwrap()
            .retire("ask:cache/04", Resolution::Allowed);
    }),
    ("transcript-avenor-runs", avenor_runs),
    ("phone-transcript-avenor-runs", avenor_runs),
    ("avenor-run-inspector", run_inspector),
    ("overview-attention", overview::attention),
    ("phone-overview-attention", overview::attention),
    ("overview-groups", overview::groups_list),
    ("overview-group-detail", overview::group_detail),
    ("phone-overview-group-detail", overview::group_detail),
    ("overview-group-conflict", overview::group_conflict),
    ("overview-groups-readonly", overview::groups_readonly),
    ("overview-workflows", overview::workflows_list),
    ("overview-workflow-detail", overview::workflow_detail),
    ("transcript-children", |s| {
        let t = transcript(s, "Check storage and routing in parallel.");
        for (runtime_id, label, agent, backend, model, status, phase, state, waiting) in [
            (
                "rt_1",
                "Storage audit",
                "horse",
                "poo",
                "deepseek-v4.1-flash",
                "Reading files",
                "working",
                RunState::Working,
                false,
            ),
            (
                "rt_2",
                "Route comparison",
                "mule",
                "poo",
                "qwen",
                "Waiting for permission",
                "waiting",
                RunState::Permission,
                true,
            ),
        ] {
            t.entries.push(Entry::Child {
                runtime_id: runtime_id.into(),
                label: label.into(),
                agent: agent.into(),
                backend: backend.into(),
                model: model.into(),
                status: status.into(),
                phase: phase.into(),
                state,
                waiting,
            });
        }
        t.append("The previous run only reported totals.");
        t.finish();
        t.entries.push(Entry::Counts {
            running: 2,
            waiting: 1,
        });
    }),
    ("transcript-compaction-handoff", |s| {
        let t = transcript(s, "Summarize the investigation and hand off the fix.");
        t.entries.extend([
            Entry::Compaction(Notice {
                summary: "Earlier messages summarized".into(),
                detail: "The importer clears more entries than it needs to. The restart test passes.".into(),
                disclosure: Default::default(),
            }),
            Entry::Handoff(Notice {
                summary: "Route cache fix".into(),
                detail: "Replace the full reset with per-route invalidation. Reproduce the stale path before changing the importer.".into(),
                disclosure: Disclosure {expanded:true,more:false},
            }),
            Entry::Generated("Cache report · 12 routes checked, 1 stale path".into()),
        ]);
    }),
    ("sidebar-empty", |s| {
        s.model = Model::load(vec![], vec![], Default::default())
    }),
    ("sidebar-projects", |_| {}),
    ("sidebar-terminal", |s| {
        let mut running = session("b", "Review cache invalidation", Some("atlas"));
        running.live = true;
        running.running = true;
        let mut jobs = session("t1", "Inspect build logs from terminal", None);
        jobs.terminal = true;
        jobs.live = true;
        jobs.working_dir = "/tmp/terminal".into();
        jobs.active_jobs = 2;
        let mut feed = session("t2", "Check feed output", None);
        feed.terminal = true;
        feed.live = true;
        feed.working_dir = "/tmp/terminal".into();
        feed.active_feeds = 1;
        s.model = Model::load(
            vec![Project {
                id: "atlas".into(),
                name: "atlas".into(),
                path: "~/Code/atlas".into(),
                work: work::project("atlas"),
            }],
            vec![running, jobs, feed],
            Default::default(),
        );
    }),
    ("sidebar-selected", selected),
    ("menu-open", menu),
    ("silks-sheet", silks),
    ("silks-cobalt", |s| {
        selected(s);
        s.appearance.accent = derby_theme::Accent::Cobalt;
        s.appearance.density = derby_theme::Density::Compact;
        s.appearance.font_size = derby_theme::FontSize::Large;
        s.model.dispatch(Action::OpenNodes);
    }),
    ("sidebar-renaming", |s| {
        selected(s);
        s.begin("b", Mode::Rename);
        s.rename.text = "Review cache eviction".into();
    }),
    ("sidebar-delete-confirm", |s| {
        selected(s);
        s.begin("b", Mode::Delete);
    }),
    ("sidebar-bind", |s| {
        s.model.dispatch(Action::Select("g".into()));
        s.begin("g", Mode::Bind);
    }),
    ("sidebar-long-names", |s| {
        let name = "regional-forecast-archive-and-historical-comparison-tools";
        s.model = Model::load(
            vec![Project {
                id: "tide".into(),
                name: name.into(),
                path: format!("~/Code/{name}"),
                work: Default::default(),
            }],
            vec![session(
                "b",
                "Reconcile station identifiers across the forecast archive and the historical records after importing the new sensor network",
                Some("tide"),
            )],
            Default::default(),
        );
        selected(s);
    }),
    ("sidebar-long-list", |s| {
        s.model.page(
            (0..10000)
                .map(|n| {
                    session(
                        &format!("run-{n:04}"),
                        &format!("Route comparison {n:04}"),
                        Some("atlas"),
                    )
                })
                .collect(),
        );
        selected(s);
    }),
];
