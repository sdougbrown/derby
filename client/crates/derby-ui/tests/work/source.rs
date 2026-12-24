use super::*;
use derby_ui::work::{ReadError, Tab, source::*};

const DESKTOP: (f32, f32) = (1280.0, 800.0);
const PATH: &str = "src/cache.rs";
fn source(rt: &Ui) -> &Source {
    &rt.state.model.work_project().unwrap().work.source
}
fn editor(rt: &Ui) -> &Editor {
    source(rt).editor.as_ref().unwrap()
}
fn update(rt: &mut Ui, f: impl FnOnce(&mut Source)) {
    rt.update(|s, _| f(&mut s.model.work_mut().unwrap().source));
    rt.frame(0.0);
}
fn contains(rt: &Ui, text: &str) -> bool {
    rt.accessibility_json().to_string().contains(text)
}
fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

#[test]
fn drill_down_back_pan_and_page_once() {
    for size in [PHONE, (820.0, 1180.0)] {
        let mut rt = scene("phone-work-overview", size);
        tap(&mut rt, "tab-source");
        tap(&mut rt, "entry-src");
        tap(&mut rt, "entry-src/cache.rs");
        assert!(rt.find("entry-src").is_none());
        target(&rt, "save");
        if size == PHONE {
            swipe(&mut rt, "editor");
            assert!(rt.scroll_offset_f64("scroll-x").unwrap().0 > 0.0);
            assert_eq!(rect(&rt, "main")[2], PHONE.0);
        }
        tap(&mut rt, "back-source");
        tap(&mut rt, "up");
        tap(&mut rt, "load-more");
        assert!(rt.find("load-more").is_none());
        assert_eq!(
            rt.elements()
                .iter()
                .filter(|e| e.key.as_deref() == Some("entry-tests"))
                .count(),
            1
        );
        tap(&mut rt, "entry-tests");
        assert!(contains(&rt, "Empty directory"));
    }
}

#[test]
fn keyboard_directory_round_trip() {
    let mut rt = scene("work-source", DESKTOP);
    click(&mut rt, "entry-src");
    assert_eq!(focus(&rt), "up");
    key(&mut rt, Key::Down);
    assert_eq!(focus(&rt), "entry-src/cache.rs");
    key(&mut rt, Key::Enter);
    assert_eq!(editor(&rt).baseline.path, PATH);
    key(&mut rt, Key::Enter);
    assert_eq!(focus(&rt), "entry-src/cache.rs");
    key(&mut rt, Key::Left);
    assert!(rt.find("entry-src").is_some());
}

#[test]
fn project_search_debounce_submit_and_open_line() {
    for size in [PHONE, DESKTOP] {
        let mut rt = scene("work-source", size);
        click(&mut rt, "source-search");
        rt.key(KeyEvent::from(Key::Text("kee".into())));
        rt.frame(0.1);
        assert!(source(&rt).results.is_none());
        key(&mut rt, Key::Text("p".into()));
        assert!(source(&rt).results.is_none());
        rt.frame(0.26);
        assert!(contains(&rt, "src/cache.rs:5:8"));
        click(&mut rt, "match-src/cache.rs-5");
        let draft = &editor(&rt).draft;
        assert!(draft.text[draft.focus..].starts_with("pub fn keep"));
        click(&mut rt, "back-source");
        click(&mut rt, "clear-search");
        click(&mut rt, "source-search");
        rt.key(KeyEvent::from(Key::Text("zzz".into())));
        rt.key(KeyEvent::from(Key::Enter));
        rt.frame(0.01);
        assert!(contains(&rt, "No matches"));
    }
}

#[test]
fn deep_match_reveals_the_active_line() {
    let mut rt = scene("work-source", PHONE);
    update(&mut rt, |s| {
        let file = s.files.get_mut(PATH).unwrap();
        file.preview_text = format!("{}needle\n", "foo\n".repeat(180));
    });
    tap(&mut rt, "source-search");
    key(&mut rt, Key::Text("needle".into()));
    key(&mut rt, Key::Enter);
    tap(&mut rt, "match-src/cache.rs-181");
    rt.frame(0.4);
    let line = rect(&rt, "active-line")[1];
    let [_, top, _, height] = rect(&rt, "editor");
    assert!((top..top + height).contains(&line), "{top} {height} {line}");
}

#[test]
fn typed_errors_retry_in_place() {
    let mut rt = scene("work-source", PHONE);
    update(&mut rt, |s| {
        s.directories.get_mut("src").unwrap().error =
            Some(ReadError::PathNotAllowed("Restricted directory".into()));
        s.search_responses.insert(
            "TTL".into(),
            Err(ReadError::ServiceUnavailable("Try again".into())),
        );
    });
    tap(&mut rt, "entry-src");
    assert!(contains(&rt, "Path not allowed"));
    target(&rt, "retry");
    tap(&mut rt, "up");
    tap(&mut rt, "source-search");
    key(&mut rt, Key::Text("TTL".into()));
    rt.frame(0.26);
    assert!(contains(&rt, "Service unavailable"));
    tap(&mut rt, "retry");
    assert!(contains(&rt, "src/cache.rs:3"));
    tap(&mut rt, "clear-search");
    update(&mut rt, |s| {
        s.files.remove("README.md");
    });
    tap(&mut rt, "entry-README.md");
    assert!(contains(&rt, "Not found"));
    tap(&mut rt, "retry");
    assert!(contains(&rt, "Not found"));
}

#[test]
fn edit_retry_success_and_fresh_attempt() {
    let mut rt = scene("work-source", DESKTOP);
    click(&mut rt, "entry-src");
    click(&mut rt, "entry-src/cache.rs");
    click(&mut rt, "save");
    assert!(source(&rt).patches.is_empty());
    let sha = editor(&rt).baseline.sha256.clone();
    click(&mut rt, "editor");
    key(&mut rt, Key::Text("owner".into()));
    assert!(contains(&rt, "Unsaved changes"));
    update(&mut rt, |s| {
        s.responses.push_back(Err(PatchError::ServiceUnavailable))
    });
    click(&mut rt, "save");
    assert!(contains(&rt, "Service unavailable"));
    assert_eq!(source(&rt).patches.len(), 1);
    let request = source(&rt).patches[0].clone();
    assert_eq!(request.original_sha256, sha);
    assert_eq!(request.path, PATH);
    assert_eq!(request.project_id, "atlas");
    assert_eq!(request.new_text, editor(&rt).draft.text);
    let id = &request.idempotency_key;
    assert!(
        (8..=128).contains(&id.len())
            && id.as_bytes()[0].is_ascii_alphanumeric()
            && id
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || "-_.:".contains(c))
    );
    click(&mut rt, "save");
    assert_eq!(source(&rt).patches[1], request);
    assert!(contains(&rt, "Saved"));
    let file = &editor(&rt).baseline;
    assert_ne!(file.sha256, sha);
    assert_eq!(file.preview_text, request.new_text);
    assert_eq!(file.size_bytes as usize, request.new_text.len());
    assert!(file.updated_at.is_some());
    assert!(!editor(&rt).dirty());
    let sha = file.sha256.clone();
    click(&mut rt, "editor");
    key(&mut rt, Key::Text("again".into()));
    click(&mut rt, "save");
    assert_ne!(source(&rt).patches[2].idempotency_key, *id);
    assert_eq!(source(&rt).patches[2].original_sha256, sha);
}

#[test]
fn replay_confirms_the_same_uncertain_save() {
    let mut rt = scene("work-editor", DESKTOP);
    update(&mut rt, |s| {
        s.responses.push_back(Err(PatchError::ExecutionUncertain));
        s.responses.push_back(Ok(PatchResult {
            path: PATH.into(),
            sha256: "d".repeat(64),
            size_bytes: 196,
            updated_at: "2026-12-14T16:22:00Z".parse().unwrap(),
            idempotency_replayed: true,
            audit_record_id: Some("record".into()),
        }));
    });
    click(&mut rt, "save");
    assert!(contains(&rt, "Save not confirmed"));
    click(&mut rt, "save");
    assert!(contains(&rt, "Already saved"));
    assert_eq!(source(&rt).patches[0], source(&rt).patches[1]);
    assert_eq!(editor(&rt).baseline.sha256, "d".repeat(64));
}

#[test]
fn stale_keeps_draft_until_reload_confirmed() {
    let mut rt = scene("work-editor", PHONE);
    let draft = editor(&rt).draft.text.clone();
    update(&mut rt, |s| {
        let file = s.files.get_mut(PATH).unwrap();
        file.sha256 = "a".repeat(64);
        file.preview_text = "latest on disk".into();
    });
    tap(&mut rt, "save");
    assert!(contains(&rt, "changed since you opened"));
    assert!(contains(&rt, "latest on disk"));
    assert!(rect(&rt, "keep-editing")[1] >= rect(&rt, "reload-latest")[1] + 44.0);
    tap(&mut rt, "keep-editing");
    tap(&mut rt, "save");
    assert_eq!(source(&rt).patches.len(), 1);
    assert_eq!(editor(&rt).draft.text, draft);
    tap(&mut rt, "reload-latest");
    assert_eq!(editor(&rt).draft.text, draft);
    tap(&mut rt, "cancel-source");
    assert_eq!(editor(&rt).draft.text, draft);
    tap(&mut rt, "reload-latest");
    tap(&mut rt, "confirm-source");
    assert_eq!(editor(&rt).draft.text, "latest on disk");
    assert!(!editor(&rt).dirty());
}

#[test]
fn save_onto_latest_checks_refreshed_sha_only_after_confirmation() {
    let mut rt = scene("work-editor-stale", DESKTOP);
    let latest = source(&rt).files[PATH].sha256.clone();
    click(&mut rt, "save-latest");
    assert_eq!(source(&rt).patches.len(), 1);
    click(&mut rt, "confirm-source");
    let p = &source(&rt).patches;
    assert_eq!(p.len(), 2);
    assert_ne!(p[0].original_sha256, latest);
    assert_eq!(p[1].original_sha256, latest);
    assert_eq!(p[1].new_text, p[0].new_text);
    assert_ne!(p[1].idempotency_key, p[0].idempotency_key);
    assert!(!editor(&rt).dirty());
}

#[test]
fn refusal_and_dirty_navigation_keep_the_owners_text() {
    let mut rt = scene("work-editor", DESKTOP);
    let draft = editor(&rt).draft.text.clone();
    for (error, reason) in [
        (PatchError::InvalidRequest, "Invalid request"),
        (PatchError::RequestTooLarge, "Request too large"),
        (PatchError::IdempotencyKeyConflict, "Save key conflict"),
    ] {
        update(&mut rt, |s| s.responses.push_back(Err(error)));
        click(&mut rt, "save");
        assert!(contains(&rt, reason));
        assert_eq!(editor(&rt).draft.text, draft);
    }
    for key in [
        "back-source",
        "back-sessions",
        "session-b",
        "work-tide",
        "tab-ledger",
    ] {
        click(&mut rt, key);
        assert!(contains(&rt, "Discard unsaved changes"), "{key}");
        click(&mut rt, "cancel-source");
        assert_eq!(editor(&rt).draft.text, draft);
    }
    click(&mut rt, "tab-ledger");
    click(&mut rt, "confirm-source");
    assert_eq!(rt.state.model.work_project().unwrap().work.tab, Tab::Ledger);
    assert!(source(&rt).editor.is_none());
}

#[test]
fn binary_and_truncated_files_never_expose_editor_or_save() {
    let mut rt = scene("work-source", PHONE);
    for (path, label) in [
        ("map.png", "image/png"),
        ("routes.csv", "Truncated preview"),
    ] {
        tap(&mut rt, &format!("entry-{path}"));
        assert!(contains(&rt, label));
        assert!(rt.find("save").is_none() && rt.find("editor").is_none());
        tap(&mut rt, "back-source");
    }
}

fn pick(rt: &mut Ui, key: &str, fraction: f32) {
    let [x, y, w, h] = rt
        .presented(key)
        .unwrap_or_else(|| panic!("missing {key}"))
        .0;
    rt.pointer_down(x + w * fraction, y + h / 2.0);
    rt.pointer_up(x + w * fraction, y + h / 2.0);
    rt.frame(0.3);
}

#[test]
fn silks_reflows_the_browser_and_preserves_the_editor() {
    let mut rt = scene("work-source", DESKTOP);
    let before = rect(&rt, "entry-src")[3];
    click(&mut rt, "nav-nodes");
    pick(&mut rt, "Density", 0.75);
    pick(&mut rt, "Font size", 0.84);
    click(&mut rt, "nav-work");
    assert!(rect(&rt, "entry-src")[3] < before);
    click(&mut rt, "entry-src");
    click(&mut rt, "entry-src/cache.rs");
    let draft = editor(&rt).draft.text.clone();
    click(&mut rt, "nav-nodes");
    assert_eq!(rt.state.model.projects().count(), 3);
    click(&mut rt, "nav-work");
    assert_eq!(editor(&rt).draft.text, draft);
}

#[test]
fn file_sizes_default_to_kilobytes_and_use_megabytes_when_large() {
    let rt = scene("work-source", DESKTOP);
    assert!(contains(&rt, "28 KB"));
    assert!(contains(&rt, "2.3 MB"));
    assert!(!contains(&rt, "28012 B"));
    assert!(contains(&rt, "Back"));
}
