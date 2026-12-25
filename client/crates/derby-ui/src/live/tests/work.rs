use super::*;
use crate::work::{Fetch, Work, source::Editor};

fn fixture(id: &str, field: &str) -> Value {
    include_str!(concat!(
        env!("CARGO_MANIFEST_DIR"),
        "/../../../contracts/derby/fixtures/valid.ndjson"
    ))
    .lines()
    .map(|l| serde_json::from_str::<Value>(l).unwrap())
    .find(|v| v["id"] == id && v.get(field).is_some())
    .unwrap()[field]
        .take()
}
fn result(id: &str) -> Value {
    fixture(id, "result")
}
fn work(ui: &Ui) -> &Work {
    &ui.state.model.work_project().unwrap().work
}
fn editor(ui: &Ui) -> &Editor {
    work(ui).source.editor.as_ref().unwrap()
}
fn shows(ui: &Ui, label: &str) -> bool {
    ui.accessibility_json().to_string().contains(label)
}
fn update(ui: &mut Ui, f: impl FnOnce(&mut Work)) {
    ui.update(|s, _| f(s.model.work_mut().unwrap()));
    ui.frame(1.);
}

impl Peer {
    fn project(dir: &tempfile::TempDir, width: f32) -> (Ui, Self) {
        let (mut ui, p) = Self::at_width(dir, width);
        p.initialize();
        p.fixture("projects.list");
        p.reply("session/list", json!({"sessions":[],"has_more":false}));
        p.until(&mut ui, |m| m.project(Some("derby")).is_some());
        assert!(ui.state.model.project(Some("atlas")).is_none());
        if width < 720. && ui.find("work-derby").is_none() {
            click(&mut ui, "open-sessions");
        }
        click(&mut ui, "work-derby");
        (ui, p)
    }
    fn fixture(&self, id: &str) {
        assert_eq!(
            self.reply(&format!("derby/{id}"), result(id)),
            fixture(id, "params")
        );
    }
    fn respond(&self, request: &Value, id: &str) {
        let field = if id.contains('/') { "error" } else { "result" };
        assert_eq!(
            request["method"],
            format!("derby/{}", id.split('/').next().unwrap())
        );
        self.put(json!({"jsonrpc":"2.0","id":request["id"],(field):fixture(id,field)}));
    }
    #[track_caller]
    fn settled(&self, ui: &mut Ui) {
        self.until(ui, |m| {
            m.work_project()
                .is_some_and(|p| matches!(p.work.fetch, Fetch::Ready | Fetch::Failed(..)))
        });
    }
    fn finish(self, ui: Ui) {
        drop(ui);
        self.thread.join().unwrap();
    }
}

#[test]
fn phone_activity_and_ledger_follow_contract_pages() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 390.);
    p.respond(&p.take(), "projects.get/not_found");
    p.settled(&mut ui);
    assert!(shows(&ui, "Not found"));
    click(&mut ui, "retry");
    for id in [
        "projects.get",
        "projects.status",
        "projects.list_ledger",
        "projects.list_tasks",
        "projects.list_automations",
    ] {
        let req = next(&p, &mut ui);
        assert_eq!(req["params"], fixture(id, "params"));
        p.respond(&req, id);
    }
    p.settled(&mut ui);
    assert!(shows(&ui, "Write specs") && shows(&ui, "1 in progress"));
    for size in [(390., 844.), (844., 390.), (820., 1180.)] {
        ui.set_viewport(size, 1.);
        ui.set_safe_area([18., 8., 12., 8.]);
        ui.set_keyboard_inset(80.);
        ui.frame(1.);
        let [x, y, w, h] = ui.presented("main").unwrap().0;
        assert!(x >= 8. && y >= 18. && x + w <= size.0 - 8. && y + h <= size.1 - 80.);
        for key in ["tab-ledger", "tab-tasks", "refresh"] {
            let [_, _, w, h] = ui.presented(key).unwrap().0;
            assert!(w >= 44. && h >= 44., "{key}: {w}x{h}");
        }
    }
    click(&mut ui, "tab-ledger");
    let mut first = result("projects.list_ledger");
    first["page"]["next_page_token"] = json!("1");
    p.reply("derby/projects.list_ledger", first);
    p.settled(&mut ui);
    click(&mut ui, "load-more");
    let mut second = result("projects.list_ledger");
    second["items"][0]["date"] = json!("2026-12-12");
    assert_eq!(
        p.reply("derby/projects.list_ledger", second),
        json!({"project_id":"derby","page_token":"1"})
    );
    p.settled(&mut ui);
    assert_eq!(work(&ui).ledger.items.len(), 2);
    assert!(ui.find("load-more").is_none());
    click(&mut ui, "ledger-2026-12-13");
    p.fixture("projects.get_ledger");
    p.settled(&mut ui);
    assert!(shows(&ui, "Write specs"));
    click(&mut ui, "back-ledger");
    assert!(ui.find("ledger-2026-12-12").is_some());
    p.finish(ui);
}

#[test]
fn live_lists_append_once_retry_and_ignore_old_tickets() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 820.);
    let stale = p.take();
    click(&mut ui, "tab-tasks");
    let old_tasks = p.take();
    click(&mut ui, "tab-automations");
    p.respond(&p.take(), "projects.list_automations/service_unavailable");
    p.settled(&mut ui);
    assert!(shows(&ui, "Service unavailable"));
    click(&mut ui, "retry");
    p.fixture("projects.list_automations");
    p.settled(&mut ui);
    assert!(shows(&ui, "display_only") && shows(&ui, "paused"));
    click(&mut ui, "tab-tasks");
    p.respond(&stale, "projects.get");
    p.respond(&old_tasks, "projects.list_tasks");
    let mut first = result("projects.list_tasks");
    first["page"]["next_page_token"] = json!("1");
    p.reply("derby/projects.list_tasks", first);
    p.settled(&mut ui);
    assert!(shows(&ui, "In progress") && shows(&ui, "medium"));
    assert!(work(&ui).detail.is_none());
    click(&mut ui, "load-more");
    let req = p.take();
    assert_eq!(
        req["params"],
        json!({"project_id":"derby","page_token":"1"})
    );
    p.respond(&req, "projects.list_tasks/service_unavailable");
    p.settled(&mut ui);
    click(&mut ui, "retry");
    let empty = json!({"items":[],"page":{"page_size":50}});
    assert_eq!(
        p.reply("derby/projects.list_tasks", empty.clone()),
        req["params"]
    );
    p.settled(&mut ui);
    assert_eq!(work(&ui).tasks.items.len(), 1);
    assert!(ui.find("load-more").is_none());
    for (id, label) in [
        ("ledger", "No ledger entries yet"),
        ("tasks", "No tasks yet"),
        ("automations", "No automations yet"),
    ] {
        click(&mut ui, &format!("tab-{id}"));
        p.reply(&format!("derby/projects.list_{id}"), empty.clone());
        p.settled(&mut ui);
        assert!(shows(&ui, label));
    }
    p.finish(ui);
}

#[test]
fn source_search_read_save_and_reconcile_stale_text() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 820.);
    let _old = p.take();
    click(&mut ui, "tab-source");
    p.fixture("source.list");
    p.settled(&mut ui);
    assert!(ui.find("entry-README.md").is_some());
    update(&mut ui, |w| {
        w.source.query = rune::TextEdit::new("Original");
        w.source.glob = rune::TextEdit::new("*.md");
    });
    let mut matches = result("source.search");
    matches["limit_hit"] = json!(true);
    assert_eq!(
        p.reply("derby/source.search", matches),
        fixture("source.search", "params")
    );
    p.settled(&mut ui);
    assert!(shows(&ui, "More matches exist"));
    click(&mut ui, "match-README.md-1");
    p.fixture("source.read");
    p.settled(&mut ui);
    assert_eq!(editor(&ui).draft.text, "Original");
    update(&mut ui, |w| {
        w.source.editor.as_mut().unwrap().draft = rune::TextEdit::new("Updated\n")
    });
    click(&mut ui, "save");
    let original = p.take();
    let mut expected = fixture("source.patch", "params");
    let key = &original["params"]["idempotency_key"];
    assert!(!key.as_str().unwrap().is_empty());
    expected["idempotency_key"] = key.clone();
    assert_eq!(original["params"], expected);
    p.respond(&original, "source.patch/execution_uncertain");
    p.settled(&mut ui);
    assert!(shows(&ui, "Save not confirmed"));
    click(&mut ui, "save");
    let retry = p.take();
    assert_eq!(retry["params"], expected);
    p.respond(&retry, "source.patch/stale_content");
    let read = next(&p, &mut ui);
    assert_eq!(read["params"], fixture("source.read", "params"));
    let mut latest = result("source.read");
    latest["preview_text"] = json!("Incoming");
    latest["sha256"] = json!("b".repeat(64));
    p.put(json!({"jsonrpc":"2.0","id":read["id"],"result":latest}));
    p.settled(&mut ui);
    assert_eq!(editor(&ui).draft.text, "Updated\n");
    assert!(ui.find("latest-text").is_some());
    click(&mut ui, "keep-editing");
    assert!(ui.find("latest-text").is_none());
    click(&mut ui, "keep-editing");
    click(&mut ui, "save-latest");
    click(&mut ui, "confirm-source");
    let save = p.take();
    assert_eq!(save["params"]["original_sha256"], latest["sha256"]);
    assert_ne!(save["params"]["idempotency_key"], *key);
    p.respond(&save, "source.patch");
    p.settled(&mut ui);
    assert!(!editor(&ui).dirty());
    assert_eq!(
        editor(&ui).baseline.sha256,
        result("source.patch")["sha256"]
    );
    update(&mut ui, |w| {
        w.source.editor.as_mut().unwrap().draft = rune::TextEdit::new("Other")
    });
    click(&mut ui, "save");
    p.respond(&p.take(), "source.patch/stale_content");
    let read = next(&p, &mut ui);
    p.respond(&read, "source.read");
    p.settled(&mut ui);
    click(&mut ui, "reload-latest");
    assert_eq!(editor(&ui).draft.text, "Other");
    click(&mut ui, "confirm-source");
    assert_eq!(editor(&ui).draft.text, "Original");
    p.finish(ui);
}

#[test]
fn returning_to_an_interrupted_save_requires_an_explicit_retry() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 820.);
    let _overview = p.take();
    click(&mut ui, "tab-source");
    p.fixture("source.list");
    p.settled(&mut ui);
    click(&mut ui, "entry-README.md");
    p.fixture("source.read");
    p.settled(&mut ui);
    update(&mut ui, |w| {
        w.source.editor.as_mut().unwrap().draft = rune::TextEdit::new("Updated\n")
    });
    click(&mut ui, "save");
    let pending = p.take();
    // A session selection from the host can preempt the visible editor.
    ui.update(|s, _| s.model.dispatch(Action::BackToSessions));
    ui.frame(1.);
    p.respond(&pending, "source.patch");
    click(&mut ui, "work-derby");
    assert_eq!(editor(&ui).draft.text, "Updated\n");
    assert!(shows(&ui, "Save not confirmed"));
    click(&mut ui, "save");
    let retry = p.take();
    assert_eq!(retry["params"], pending["params"]);
    p.respond(&retry, "source.patch");
    p.settled(&mut ui);
    assert!(!editor(&ui).dirty());
    p.finish(ui);
}

#[test]
fn git_changes_diff_and_paged_log_are_read_only() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 844.);
    let _old = p.take();
    click(&mut ui, "tab-git");
    p.fixture("git.status");
    p.settled(&mut ui);
    assert!(shows(&ui, "notes.txt"));
    click(&mut ui, "diff-staged-README.md");
    let diff = p.take();
    assert_eq!(diff["params"], fixture("git.diff", "params"));
    p.respond(&diff, "git.diff/path_not_allowed");
    p.settled(&mut ui);
    assert!(shows(&ui, "Path not allowed"));
    click(&mut ui, "retry");
    let mut r = result("git.diff");
    r["truncated"] = json!(true);
    assert_eq!(p.reply("derby/git.diff", r), diff["params"]);
    p.settled(&mut ui);
    assert!(shows(&ui, "Diff truncated"));
    assert!(ui.find("save").is_none());
    click(&mut ui, "git-branches");
    p.fixture("git.branches");
    p.settled(&mut ui);
    assert!(shows(&ui, "Current") && shows(&ui, "main"));
    click(&mut ui, "git-log");
    let mut first = result("git.log");
    first["page"]["next_page_token"] = json!("1");
    assert_eq!(
        p.reply("derby/git.log", first),
        fixture("git.log", "params")
    );
    p.settled(&mut ui);
    click(&mut ui, "load-more");
    let mut second = result("git.log");
    second["items"][0]["commit_sha"] = json!("b".repeat(40));
    assert_eq!(
        p.reply("derby/git.log", second),
        json!({"project_id":"derby","page_token":"1"})
    );
    p.settled(&mut ui);
    assert!(ui.find("load-more").is_none());
    assert_eq!(work(&ui).git.log.items.len(), 2);
    p.finish(ui);
}

#[test]
fn source_folder_pages_and_scoped_regex_ignore_late_read() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::project(&dir, 820.);
    let _old = p.take();
    click(&mut ui, "tab-source");
    let mut root = result("source.list");
    root["items"] = json!([{"kind":"directory","name":"src","path":"src"}]);
    p.reply("derby/source.list", root);
    p.settled(&mut ui);
    click(&mut ui, "entry-src");
    let mut page = result("source.list");
    page["items"][0]["path"] = json!("src/README.md");
    page["page"]["next_page_token"] = json!("1");
    assert_eq!(
        p.reply("derby/source.list", page),
        json!({"project_id":"derby","path":"src"})
    );
    p.settled(&mut ui);
    click(&mut ui, "load-more");
    assert_eq!(
        p.reply(
            "derby/source.list",
            json!({"items":[],"page":{"page_size":50}})
        ),
        json!({"project_id":"derby","path":"src","page_token":"1"})
    );
    p.settled(&mut ui);
    assert!(ui.find("load-more").is_none());
    click(&mut ui, "entry-src/README.md");
    let read = p.take();
    assert_eq!(
        read["params"],
        json!({"project_id":"derby","path":"src/README.md"})
    );
    click(&mut ui, "back-source");
    let _list = p.take();
    click(&mut ui, "search-mode");
    update(&mut ui, |w| {
        w.source.query = rune::TextEdit::new("Orig.*");
        w.source.glob = rune::TextEdit::new("*.md");
    });
    p.respond(&read, "source.read/path_not_allowed");
    assert_eq!(
        p.reply(
            "derby/source.search",
            json!({"matches":[],"timed_out":true,"limit_hit":false})
        ),
        json!({"project_id":"derby","mode":"regex","query":"Orig.*","path":"src","file_glob":"*.md"})
    );
    p.settled(&mut ui);
    assert!(shows(&ui, "search timed out") && !shows(&ui, "Path not allowed"));
    p.finish(ui);
}

#[test]
fn project_session_and_host_changes_retire_the_previous_generation() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    let mut catalog = result("projects.list");
    let mut other = catalog["items"][0].clone();
    other["id"] = json!("other");
    other["name"] = json!("Other");
    catalog["items"].as_array_mut().unwrap().push(other);
    p.reply("derby/projects.list", catalog);
    p.reply("session/list",json!({"sessions":[{"session_id":"s","mode":"logged","name":"Unbound","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}));
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    click(&mut ui, "work-derby");
    let old = p.take();
    click(&mut ui, "work-other");
    let other = p.take();
    assert_eq!(other["params"]["project_id"], "other");
    p.respond(&old, "projects.get");
    p.respond(&other, "projects.get/not_found");
    p.settled(&mut ui);
    assert!(shows(&ui, "Not found"));
    assert!(
        ui.state
            .model
            .project(Some("derby"))
            .unwrap()
            .work
            .detail
            .is_none()
    );
    click(&mut ui, "work-derby");
    let current = p.take();
    click(&mut ui, "session-s");
    p.respond(&current, "projects.get");
    assert!(ui.state.model.work_project().is_none());
    assert!(ui.state.model.selected().unwrap().project_id.is_none());
    let second = tempfile::tempdir().unwrap();
    let (mut next, q) = Peer::project(&second, 820.);
    q.respond(&q.take(), "projects.get/service_unavailable");
    q.settled(&mut next);
    assert!(shows(&next, "Service unavailable") && !shows(&next, "Write specs"));
    p.finish(ui);
    q.finish(next);
}

#[test]
fn worktrees_live_fetch_populates_models_and_switcher_controls() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::at_width(&dir, 960.);
    p.set_worktrees(json!([
        {
            "id": "main",
            "name": "derby",
            "path_display": "~/Code/derby",
            "branch": "main",
            "head_sha": "1111111111111111111111111111111111111111",
            "is_main": true,
            "dirty": false,
            "modified_count": 0,
            "untracked_count": 0,
            "merged": false,
            "prunable": false
        },
        {
            "id": "wt_abcdef012345",
            "name": "derby-feat",
            "path_display": "~/Code/_wt/derby-feat",
            "branch": "feat/worktrees",
            "head_sha": "2222222222222222222222222222222222222222",
            "is_main": false,
            "dirty": true,
            "modified_count": 2,
            "untracked_count": 1,
            "merged": false,
            "prunable": false
        }
    ]));
    p.initialize();
    p.fixture("projects.list");
    p.reply("session/list", json!({"sessions":[],"has_more":false}));
    p.until(&mut ui, |m| m.project(Some("derby")).is_some());

    click(&mut ui, "work-derby");
    let _overview = p.take();
    click(&mut ui, "tab-git");
    p.fixture("git.status");
    p.until(&mut ui, |m| {
        m.project(Some("derby"))
            .is_some_and(|proj| proj.work.worktrees.len() == 2)
    });
    let worktrees = &ui.state.model.project(Some("derby")).unwrap().work.worktrees;
    assert_eq!(worktrees[0].id, "main");
    assert!(worktrees[0].is_main);
    assert!(!worktrees[0].dirty);
    assert_eq!(worktrees[1].id, "wt_abcdef012345");
    assert_eq!(worktrees[1].branch.as_deref(), Some("feat/worktrees"));
    assert!(!worktrees[1].is_main);
    assert!(worktrees[1].dirty);
    assert_eq!(worktrees[1].modified_count, 2);
    assert_eq!(worktrees[1].untracked_count, 1);
    assert!(!worktrees[1].merged);
    assert!(!worktrees[1].prunable);
    p.settled(&mut ui);
    assert!(ui.find("worktree-switcher").is_some());
    assert!(ui.find("git-worktrees").is_some());
    click(&mut ui, "git-worktrees");
    p.settled(&mut ui);
    assert!(shows(&ui, "feat/worktrees") && shows(&ui, "derby-feat"));
    p.finish(ui);
}

fn next(p: &Peer, ui: &mut Ui) -> Value {
    let start = Instant::now();
    loop {
        if let Ok(req) = p.frames.try_recv() {
            return req;
        }
        p.wake
            .recv_timeout(WAIT.saturating_sub(start.elapsed()))
            .unwrap();
        ui.frame(1.);
    }
}
