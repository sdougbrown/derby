use super::*;
use derby_ui::work::{ReadError, Tab, git::*};

const DESKTOP: (f32, f32) = (1280.0, 800.0);
const SHA: &str = "eb1ad754fab0d2d6e198ffffbfa2489bbc3bca77";
fn git(rt: &Ui) -> &Git {
    &rt.state.model.work_project().unwrap().work.git
}
fn update(rt: &mut Ui, f: impl FnOnce(&mut Git)) {
    rt.update(|s, _| f(&mut s.model.work_mut().unwrap().git));
    rt.frame(0.0);
}
fn contains(rt: &Ui, value: &str) -> bool {
    rt.accessibility_json().to_string().contains(value)
}
fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap();
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

#[test]
fn keyboard_tabs_and_scoped_diff_round_trip() {
    for size in [DESKTOP, PHONE] {
        let mut rt = scene("work-source", size);
        click(&mut rt, "tab-source");
        key(&mut rt, Key::Right);
        assert_eq!(focus(&rt), "tab-git");
        key(&mut rt, Key::Tab);
        assert_eq!(focus(&rt), "git-status");
        for (direction, expected) in [
            (Key::Right, Section::Branches),
            (Key::Right, Section::Log),
            (Key::Home, Section::Status),
        ] {
            key(&mut rt, direction);
            assert_eq!(git(&rt).section, expected);
        }
        key(&mut rt, Key::Tab);
        key(&mut rt, Key::Tab);
        let row = focus(&rt).to_owned();
        assert_eq!(row, "diff-staged-docs/import.md");
        key(&mut rt, Key::Enter);
        assert_eq!(focus(&rt), "back-status");
        key(&mut rt, Key::Enter);
        assert_eq!(focus(&rt), row);
    }
}

#[test]
fn touch_navigation_survives_session_and_resize() {
    let mut rt = scene("phone-work-overview", PHONE);
    swipe(&mut rt, "work-tablist");
    for _ in 0..20 {
        rt.frame(0.1);
    }
    tap(&mut rt, "tab-git");
    tap(&mut rt, "git-branches");
    assert!(contains(&rt, "Current"));
    tap(&mut rt, "git-log");
    for size in [DESKTOP, (820.0, 1180.0), PHONE] {
        rt.set_viewport(size, 1.0);
        rt.frame(0.3);
        assert!(rt.find("load-more").is_some());
    }
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "session-b");
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "work-atlas");
    assert_eq!(rt.state.model.work_project().unwrap().work.tab, Tab::Git);
    assert_eq!(git(&rt).section, Section::Log);
    tap(&mut rt, "git-status");
    assert!(contains(&rt, "Dirty"));
}

#[test]
fn paths_and_whole_scopes_return_to_the_selected_row() {
    let mut rt = scene("phone-work-git-status", PHONE);
    assert!(contains(&rt, SHA));
    for (scope, path) in [
        (Scope::Staged, Some("src/cache.rs")),
        (Scope::Working, Some("README.md")),
        (
            Scope::Working,
            Some("reports/regional-timetable-comparison.csv"),
        ),
        (Scope::Staged, None),
        (Scope::Working, None),
    ] {
        let prefix = if scope == Scope::Staged {
            "staged"
        } else {
            "working"
        };
        let row = format!("diff-{prefix}-{}", path.unwrap_or_default());
        tap(&mut rt, &row);
        let selected = git(&rt).selected.as_ref().unwrap();
        assert_eq!((selected.scope, selected.path.as_deref()), (scope, path));
        if path.is_some_and(|p| p.starts_with("reports/")) {
            assert!(contains(&rt, "No changes in this diff"));
        } else {
            assert!(contains(&rt, "Unified diff"));
        }
        tap(&mut rt, "back-status");
        assert_eq!(focus(&rt), row);
    }
    assert!(contains(
        &scene("work-git-clean", DESKTOP),
        "Working tree clean"
    ));
}

#[test]
fn scrolled_status_retains_position() {
    let mut rt = scene("work-git-status", (390.0, 420.0));
    rt.wheel(150.0, 300.0, -210.0);
    rt.frame(0.6);
    let row = "diff-working-README.md";
    let before = rect(&rt, row)[1];
    tap(&mut rt, row);
    tap(&mut rt, "back-status");
    assert_eq!(focus(&rt), row);
    assert!((rect(&rt, row)[1] - before).abs() < 1.0);
}

#[test]
fn diff_pans_inside_phone_and_reflows_with_silks() {
    let mut rt = scene("phone-work-git-diff", PHONE);
    assert!(contains(&rt, "Diff truncated") && contains(&rt, "+const TTL"));
    let before = rect(&rt, "line-1")[3];
    swipe(&mut rt, "git-diff");
    assert!(rt.scroll_offset_f64("git-diff").unwrap().0 > 0.0);
    assert_eq!(rect(&rt, "main")[2], PHONE.0);
    tap(&mut rt, "nav-nodes");
    let [x, y, w, h] = rect(&rt, "Font size");
    tap_at(&mut rt, x + w * 0.84, y + h * 0.5);
    assert_eq!(
        rt.state.appearance().font_size,
        derby_theme::FontSize::Large
    );
    tap(&mut rt, "nav-work");
    assert!(rect(&rt, "line-1")[3] > before);
    assert_eq!(rect(&rt, "main")[2], PHONE.0);
}

#[test]
fn read_errors_retry_in_context() {
    let mut rt = scene("work-git-status", PHONE);
    update(&mut rt, |g| {
        g.status_error = Some(ReadError::NotFound("Unknown project".into()))
    });
    assert!(contains(&rt, "Not found. Unknown project"));
    tap(&mut rt, "retry");
    tap(&mut rt, "diff-staged-src/cache.rs");
    update(&mut rt, |g| {
        g.diff_error = Some(ReadError::PathNotAllowed("Restricted path".into()))
    });
    assert!(contains(&rt, "Path not allowed. Restricted path"));
    tap(&mut rt, "retry");
    assert!(contains(&rt, "+const TTL"));
    tap(&mut rt, "git-branches");
    update(&mut rt, |g| {
        g.branches_error = Some(ReadError::ServiceUnavailable("Try later".into()))
    });
    assert!(contains(&rt, "Service unavailable. Try later"));
    tap(&mut rt, "retry");
    assert!(contains(&rt, "Current"));
}

#[test]
fn branch_identity_disagreement_and_detached_head() {
    let mut rt = scene("work-git-branches", PHONE);
    assert!(contains(&rt, "Read-only") && contains(&rt, SHA));
    update(&mut rt, |g| g.branches.current = "main".into());
    assert!(contains(&rt, "Branch mismatch") && !contains(&rt, "Current"));
    update(&mut rt, |g| {
        g.branches.items.clear();
        g.branches.current = "HEAD".into();
    });
    assert!(contains(&rt, "Detached HEAD") && contains(&rt, "No local branches"));
}

#[test]
fn log_details_paging_and_retry_keep_loaded_commits() {
    for fail in [false, true] {
        let mut rt = scene("work-git-log", PHONE);
        let row = format!("log-{SHA}");
        let height = rect(&rt, &row)[3];
        tap(&mut rt, &row);
        assert!(rect(&rt, &row)[3] > height && contains(&rt, "2026-12-14T16:22:05"));
        tap(&mut rt, &row);
        let token = git(&rt).log.next_page_token.clone();
        if fail {
            update(&mut rt, |g| {
                g.log.error = Some(ReadError::InvalidPagination("Page expired".into()))
            });
            assert_eq!(git(&rt).log.next_page_token, token);
            assert!(contains(&rt, "Page expired") && rt.find(&row).is_some());
            tap(&mut rt, "retry");
        } else {
            tap(&mut rt, "load-more");
        }
        assert!(contains(&rt, "Import sample routes"));
        assert!(git(&rt).log.next_page_token.is_none());
        assert!(contains(&rt, "disabled"));
        click(&mut rt, "load-more");
        assert_eq!(git(&rt).log.items.len(), 8);
        assert!(git(&rt).log.error.is_none());
        update(&mut rt, |g| g.log.items.clear());
        assert!(contains(&rt, "No commits yet"));
    }
}

#[test]
fn git_accessibility_exposes_only_read_controls() {
    fn check(node: &serde_json::Value) {
        if node["role"] == "button" {
            let key = node["key"].as_str().unwrap_or_default();
            assert!(
                matches!(
                    key,
                    "open-sessions"
                        | "back-sessions"
                        | "back-status"
                        | "load-more"
                        | "nav-sessions"
                        | "nav-overview"
                        | "nav-work"
                        | "nav-nodes"
                        | "nav-new"
                ) || key.starts_with("diff-")
                    || key.starts_with("log-"),
                "{node}"
            );
        }
        if let Some(children) = node["children"].as_array() {
            for child in children {
                check(child);
            }
        }
    }
    for name in [
        "work-git-status",
        "work-git-diff",
        "work-git-log",
        "work-git-branches",
    ] {
        check(&scene(name, PHONE).accessibility_json());
    }
}

#[test]
fn worktree_switcher_and_section_switch_worktrees_and_clear_cached_views() {
    let mut rt = scene("work-git-status", DESKTOP);
    assert!(rt.find("git-worktrees").is_none());
    assert!(rt.find("worktree-switcher").is_none());
    let work = rt.state.model.work_mut().unwrap();
    work.worktrees = vec![
        derby_ui::work::Worktree {
            id: "main".into(),
            name: "atlas".into(),
            path_display: "~/Code/atlas".into(),
            branch: Some("main".into()),
            head_sha: "a".repeat(40),
            is_main: true,
            dirty: false,
            modified_count: 0,
            untracked_count: 0,
            merged: false,
            prunable: false,
        },
        derby_ui::work::Worktree {
            id: "wt_0123456789ab".into(),
            name: "poo-limit-reset".into(),
            path_display: "~/Code/_wt/atlas-poo-limit-reset".into(),
            branch: Some("feat/poo-limit-reset".into()),
            head_sha: "b".repeat(40),
            is_main: false,
            dirty: true,
            modified_count: 2,
            untracked_count: 1,
            merged: true,
            prunable: false,
        },
        derby_ui::work::Worktree {
            id: "wt_abcdef012345".into(),
            name: "old-branch".into(),
            path_display: "~/Code/_wt/atlas-old".into(),
            branch: None,
            head_sha: "c".repeat(40),
            is_main: false,
            dirty: false,
            modified_count: 0,
            untracked_count: 0,
            merged: false,
            prunable: true,
        },
    ];
    work.git.section = Section::Worktrees;
    rt.frame(0.3);
    assert!(rt.find("git-worktrees").is_some());
    assert!(rt.find("worktree-switcher").is_some());
    for needle in [
        "poo-limit-reset",
        "main",
        "merged",
        "prunable",
        "dirty (2 mod, 1 untracked)",
        "clean",
        "detached",
    ] {
        assert!(contains(&rt, needle), "missing {needle}");
    }
    assert!(rt.find("worktree-wt_0123456789ab").is_some());
    assert!(rt.find("worktree-switch-wt_0123456789ab").is_some());
    click(&mut rt, "worktree-switch-wt_0123456789ab");
    let work = rt.state.model.work_mut().unwrap();
    assert_eq!(work.worktree_id.as_deref(), Some("wt_0123456789ab"));
    assert!(work.git.status.is_none());
    assert!(work.source.files.is_empty());
    assert!(work.source.directories.is_empty());
    rt.frame(0.3);
    click(&mut rt, "worktree-wt_abcdef012345");
    assert_eq!(
        rt.state.model.work_mut().unwrap().worktree_id.as_deref(),
        Some("wt_abcdef012345")
    );
    rt.frame(0.3);
    click(&mut rt, "worktree-switch-main");
    assert_eq!(rt.state.model.work_mut().unwrap().worktree_id, None);
}
