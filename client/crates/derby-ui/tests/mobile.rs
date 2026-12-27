#[path = "work/git.rs"]
mod git;
#[path = "mobile/settings.rs"]
mod settings;
#[path = "work/source.rs"]
mod source;
use derby_ui::{SCENES, State, app, model::ActiveView, room_scene};
use rune::{Env, Key, KeyEvent, Runtime, TouchPhase};

type Ui = Runtime<State>;
const PHONE: (f32, f32) = (390.0, 844.0);
fn scene(name: &str, size: (f32, f32)) -> Ui {
    let mut state = State::default();
    SCENES.iter().find(|(n, _)| *n == name).unwrap().1(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime(size, Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}
fn rect(rt: &Ui, key: &str) -> [f32; 4] {
    rt.presented(key)
        .unwrap_or_else(|| panic!("missing {key}"))
        .0
}
fn target(rt: &Ui, key: &str) {
    let [_, _, w, h] = rect(rt, key);
    assert!(w >= 44.0 && h >= 44.0, "{key}: {w} x {h}");
}
fn tap_at(rt: &mut Ui, x: f32, y: f32) {
    let at = rt.clock();
    rt.touch(1, TouchPhase::Started, x, y, at);
    rt.touch(1, TouchPhase::Ended, x, y, at + 0.05);
    rt.frame(0.3);
}
fn tap(rt: &mut Ui, key: &str) {
    target(rt, key);
    let (x, y) = rt.find(key).unwrap();
    let (w, h) = rt.viewport();
    assert!(
        (0.0..w).contains(&x) && (0.0..h).contains(&y),
        "{key} at {x}, {y}"
    );
    tap_at(rt, x, y);
}
fn key(rt: &mut Ui, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}
fn focus(rt: &Ui) -> &str {
    rt.presented_focus_key().unwrap()
}

#[test]
fn wide_work_keeps_the_project_session_in_reach() {
    let mut rt = scene("sidebar-selected", (1600.0, 900.0));
    for key in ["work-atlas", "tab-tasks"] {
        let (x, y) = rt.find(key).unwrap();
        tap_at(&mut rt, x, y);
    }
    assert!(rt.find("transcript").is_some());
    assert!(rt.find("task-t0").is_some());
    rt.set_viewport(PHONE, 1.0);
    rt.frame(0.3);
    assert!(rt.find("transcript").is_none());
    assert!(rt.find("task-t0").is_some());
    rt.set_viewport((1600.0, 900.0), 1.0);
    rt.frame(0.4);
    tap(&mut rt, "resume-session");
    assert!(rt.find("message").is_some());
}

#[test]
fn work_follows_the_project_across_drawer_session_and_resize() {
    let mut rt = scene("sidebar-selected", PHONE);
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "work-atlas");
    assert!(rt.find("drawer").is_none() && rt.find("message").is_none());
    for tab in ["tab-overview", "tab-ledger", "tab-tasks", "tab-automations"] {
        target(&rt, tab);
    }
    tap(&mut rt, "tab-tasks");
    for width in [820.0, 1280.0, 390.0] {
        rt.set_viewport((width, 844.0), 1.0);
        rt.frame(0.3);
        assert!(rt.find("task-t0").is_some());
    }
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "session-b");
    assert!(rt.find("message").is_some());
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "work-atlas");
    assert!(rt.find("task-t0").is_some());
    tap(&mut rt, "back-sessions");
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
}

#[test]
fn work_menu_returns_to_the_project_or_opens_work() {
    for size in [PHONE, (820.0, 1180.0)] {
        let mut rt = scene("sidebar-selected", size);
        if size == PHONE {
            tap(&mut rt, "open-sessions");
        }
        tap(&mut rt, "project-actions-atlas");
        assert_eq!(focus(&rt), "open-work");
        key(&mut rt, Key::Escape);
        assert_eq!(focus(&rt), "project-actions-atlas");
        tap(&mut rt, "project-actions-atlas");
        tap(&mut rt, "toggle-project");
        assert!(rt.find("session-b").is_none());
        tap(&mut rt, "project-actions-atlas");
        tap(&mut rt, "open-work");
        assert!(rt.find("tab-overview").is_some() && rt.find("drawer").is_none());
    }
}

#[test]
fn work_next_entry_can_cross_a_page_boundary() {
    let mut rt = scene("phone-work-ledger", PHONE);
    tap(&mut rt, "ledger-2026-12-09");
    tap(&mut rt, "next-entry");
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("8 December 2026")
    );
    tap(&mut rt, "back-ledger");
    assert_eq!(focus(&rt), "ledger-2026-12-08");
    assert!(rt.find("load-more").is_none());
}

#[test]
fn work_ledger_retry_paging_and_markdown_round_trip() {
    let mut rt = scene("work-ledger-error", PHONE);
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("Could not load the ledger")
    );
    tap(&mut rt, "retry");
    assert!(rt.find("retry").is_none());
    let day = "ledger-2026-12-08";
    assert!(rt.find(day).is_none());
    tap(&mut rt, "load-more");
    assert!(rt.find("load-more").is_none());
    assert_eq!(
        rt.elements()
            .iter()
            .filter(|e| e.key.as_deref() == Some(day))
            .count(),
        1
    );
    tap(&mut rt, day);
    tap(&mut rt, "next-entry");
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("7 December 2026")
    );
    tap(&mut rt, "previous-entry");
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("8 December 2026")
    );
    tap(&mut rt, "back-ledger");
    assert_eq!(focus(&rt), day);
    tap(&mut rt, "ledger-2026-12-14");
    assert!(rt.accessibility_json().to_string().contains("Import check"));
}

#[test]
fn work_stacked_rows_wrap_and_page_without_overflow() {
    let mut rt = scene("phone-work-ledger", PHONE);
    for (tab, row, last) in [
        ("tab-ledger", "ledger-2026-12-12", "ledger-2026-12-07"),
        ("tab-tasks", "task-t1", "task-t7"),
        ("tab-automations", "automation-a1", "automation-a6"),
    ] {
        tap(&mut rt, tab);
        target(&rt, row);
        let [x, _, w, h] = rect(&rt, row);
        assert!(
            x >= 16.0 && x + w <= PHONE.0 - 16.0 && h > 72.0,
            "{row}: {x} {w} {h}"
        );
        assert!(rt.find(last).is_none());
        tap(&mut rt, "load-more");
        assert!(rt.find(last).is_some() && rt.find("load-more").is_none());
    }
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "work-quarry");
    for (tab, label) in [
        ("tab-overview", "No status yet"),
        ("tab-ledger", "No ledger entries yet"),
        ("tab-tasks", "No tasks yet"),
        ("tab-automations", "No automations yet"),
    ] {
        tap(&mut rt, tab);
        assert!(rt.accessibility_json().to_string().contains(label));
        assert!(rt.find("load-more").is_none());
    }
}

#[test]
fn work_tabs_pan_independently_on_narrow_phones() {
    let mut rt = scene("phone-work-overview", (300.0, 720.0));
    swipe(&mut rt, "work-tablist");
    for _ in 0..20 {
        rt.frame(0.1);
    }
    assert!(rt.scroll_offset_f64("work-tablist").unwrap().0 > 0.0);
    tap(&mut rt, "tab-automations");
    assert!(rt.find("automation-a0").is_some());
}
#[test]
fn drawer_traps_focus_and_returns_it_on_every_dismissal() {
    let mut rt = scene("sidebar-selected", PHONE);
    for exit in ["escape", "scrim", "close-sessions", "session-c"] {
        tap(&mut rt, "open-sessions");
        assert_eq!(focus(&rt), "close-sessions");
        for _ in 0..8 {
            key(&mut rt, Key::Tab);
            assert!(
                rt.elements()
                    .iter()
                    .any(|el| el.focused && el.path.contains("/drawer/")),
                "{}",
                focus(&rt)
            );
        }
        match exit {
            "escape" => key(&mut rt, Key::Escape),
            "scrim" => tap_at(&mut rt, 378.0, 360.0),
            _ => tap(&mut rt, exit),
        }
        assert!(rt.find("drawer").is_none(), "{exit}");
        assert_eq!(focus(&rt), "open-sessions", "{exit}");
        if exit == "session-c" {
            assert_eq!(rt.state.model.selected().unwrap().id, "c");
        }
    }
}
#[test]
fn group_state_and_row_actions_work_by_touch() {
    for size in [PHONE, (820.0, 1180.0)] {
        let mut rt = scene("sidebar-selected", size);
        if size == PHONE {
            tap(&mut rt, "open-sessions");
        }
        for control in ["open-filter", "session-b", "actions-b"] {
            target(&rt, control);
        }
        tap(&mut rt, "project-atlas");
        if size == PHONE {
            tap(&mut rt, "close-sessions");
            tap(&mut rt, "open-sessions");
        }
        assert!(rt.find("session-b").is_none());
        tap(&mut rt, "project-atlas");
        tap(&mut rt, "actions-c");
        assert_eq!(rt.state.model.selected().unwrap().id, "c");
        tap(&mut rt, "fork");
        assert_eq!(
            rt.state.model.selected().unwrap().title,
            "Update the setup guide (fork)"
        );
    }
}

#[test]
fn drawer_preserves_scroll() {
    let mut rt = scene("sidebar-long-list", PHONE);
    tap(&mut rt, "open-sessions");
    rt.update(|_, tx| tx.scroll_to_instant("sidebar-scroll", 0.0, 3000.0));
    rt.frame(0.3);
    assert_eq!(rt.scroll_offset_f64("sidebar-scroll").unwrap().1, 3000.0);
    tap(&mut rt, "close-sessions");
    tap(&mut rt, "open-sessions");
    assert_eq!(rt.scroll_offset_f64("sidebar-scroll").unwrap().1, 3000.0);
    // After touch input, rotating to a Wide viewport (e.g. iPad landscape) keeps 44pt touch rows.
    for width in [720.0, 1024.0, 719.0] {
        rt.set_viewport((width, 844.0), 1.0);
        rt.frame(0.3);
        let offset = rt.scroll_offset_f64("sidebar-scroll").unwrap().1;
        assert_eq!((offset / 44.0) as u32, 68, "touch {width}: {offset}");
    }
    // Without touch controls (desktop window resize), Wide shrinks rows to 28pt and rescales scroll.
    let mut desktop = scene("sidebar-long-list", (719.0, 844.0));
    let (ox, oy) = desktop.find("open-sessions").unwrap();
    desktop.pointer_down(ox, oy);
    desktop.pointer_up(ox, oy);
    desktop.frame(0.3);
    desktop.update(|_, tx| tx.scroll_to_instant("sidebar-scroll", 0.0, 3000.0));
    desktop.frame(0.3);
    for width in [720.0, 1024.0, 719.0] {
        desktop.set_viewport((width, 844.0), 1.0);
        desktop.frame(0.3);
        let offset = desktop.scroll_offset_f64("sidebar-scroll").unwrap().1;
        let height = if width == 1024.0 { 28.0 } else { 44.0 };
        assert_eq!((offset / height) as u32, 68, "desktop {width}: {offset}");
    }
}

#[test]
fn resizing_preserves_the_readers_place() {
    let mut rt = scene("sidebar-selected", PHONE);
    rt.update(|s, _| {
        let t = s.model.transcript_mut("b").unwrap();
        for i in 0..50 {
            t.append(&format!("Line {i}"));
            t.finish();
        }
    });
    rt.frame(0.3);
    rt.update(|_, tx| tx.scroll_to_instant("messages-b", 0.0, 500.0));
    rt.frame(0.3);
    rt.frame(0.3);
    for width in [719.0, 720.0, 1024.0, 390.0] {
        rt.set_viewport((width, 844.0), 1.0);
        rt.frame(0.3);
        assert_eq!(
            rt.scroll_offset_f64("messages-b").unwrap().1,
            500.0,
            "{width}"
        );
    }
}

#[test]
fn menu_stays_on_screen_and_hands_focus_to_inline_rename() {
    let mut rt = scene("sidebar-long-names", PHONE);
    for attempt in 0..3 {
        tap(&mut rt, "session-actions");
        assert_eq!(focus(&rt), "start-rename");
        key(&mut rt, Key::Tab);
        assert!(
            rt.elements()
                .iter()
                .any(|e| e.focused && e.path.contains("/actions-menu/"))
        );
        let [x, y, w, h] = rect(&rt, "actions-menu");
        assert!(
            x >= 0.0 && y >= 0.0 && w > 330.0 && x + w <= 390.0 && y + h <= 844.0,
            "{x},{y} {w}x{h}"
        );
        for name in ["start-rename", "bind", "fork", "kill", "delete"] {
            target(&rt, name);
        }
        match attempt {
            0 => key(&mut rt, Key::Escape),
            1 => tap_at(&mut rt, 20.0, 300.0),
            _ => break,
        }
        assert_eq!(focus(&rt), "session-actions");
    }
    tap(&mut rt, "start-rename");
    assert_eq!(focus(&rt), "rename");
    key(&mut rt, Key::Text("New title".into()));
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.selected().unwrap().title, "New title");
    tap(&mut rt, "session-title");
    key(&mut rt, Key::Escape);
    assert!(rt.find("rename").is_none());
}

#[test]
fn resizing_keeps_filter_selection_draft_and_open_menu() {
    let mut rt = scene("sidebar-selected", PHONE);
    tap(&mut rt, "message");
    key(&mut rt, Key::Text("draft".into()));
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "open-filter");
    key(&mut rt, Key::Text("Review".into()));
    tap(&mut rt, "close-sessions");
    tap(&mut rt, "session-actions");
    for w in [719.0, 720.0, 1023.0, 1024.0, 720.0, 719.0] {
        rt.set_viewport((w, 844.0), 1.0);
        rt.frame(0.3);
        assert_eq!(rt.state.model.selected().unwrap().id, "b");
        assert_eq!(rt.state.model.draft().unwrap().edit.text, "draft");
        assert!(rt.find("actions-menu").is_some());
        if w >= 720.0 {
            assert!(rt.find("session-a").is_none());
            assert!(rt.find("session-b").is_some());
            if w < 1024.0 {
                assert_eq!(rect(&rt, "main")[0], 220.0);
            }
        } else {
            assert_eq!(rect(&rt, "main")[2], w);
        }
    }
    key(&mut rt, Key::Escape);
    tap(&mut rt, "open-sessions");
    assert!(rt.find("session-a").is_none());
    assert!(rt.find("session-b").is_some());
}

#[test]
fn touch_permission_disclosure_stack_and_pinned_summary() {
    use derby_ui::transcript::{Decision, Entry};
    for (name, decision) in [("deny", Decision::Deny), ("allow", Decision::Allow)] {
        let mut rt = scene("transcript-permission-ask", PHONE);
        let [x, y, w, h] = rect(&rt, "deny");
        let [ax, ay, aw, _] = rect(&rt, "allow");
        assert!(w >= 330.0 && x == ax && w == aw && y + h <= ay);
        tap(&mut rt, "expand-3");
        assert!(
            !rt.accessibility_json()
                .to_string()
                .contains("Related call arguments")
        );
        tap(&mut rt, "expand-3");
        assert!(
            rt.accessibility_json()
                .to_string()
                .contains("Related call arguments")
        );
        rt.update(|s, _| {
            s.model
                .transcript_mut("b")
                .unwrap()
                .entries
                .insert(0, Entry::User("Earlier turn\n".repeat(80)))
        });
        rt.frame(0.3);
        rt.wheel(200.0, 320.0, 360.0);
        rt.frame(0.3);
        rt.frame(0.3);
        let [_, top, _, height] = rect(&rt, "latest");
        assert!(top + height <= rect(&rt, "message")[1]);
        tap(&mut rt, "latest");
        tap(&mut rt, name);
        assert_eq!(
            rt.state
                .model
                .transcript("b")
                .unwrap()
                .answer()
                .unwrap()
                .decision,
            decision
        );
    }
}

fn swipe(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap();
    let at = rt.clock();
    rt.touch(1, TouchPhase::Started, x + 120.0, y, at);
    rt.touch(1, TouchPhase::Moved, x, y, at + 0.1);
    rt.touch(1, TouchPhase::Moved, x - 120.0, y, at + 0.2);
    rt.touch(1, TouchPhase::Ended, x - 120.0, y, at + 0.3);
    rt.frame(0.3);
}

#[test]
fn long_code_pans_without_widening_the_transcript() {
    let mut rt = scene("sidebar-selected", PHONE);
    let token = "r".repeat(150);
    rt.update(|s, _| {
        let t = s.model.transcript_mut("b").unwrap();
        t.append(&format!(
            "https://example.com/{token}\n\n```rust\n{token}\n```"
        ));
        t.finish();
    });
    rt.frame(0.3);
    let [x, _, w, _] = rect(&rt, "transcript");
    assert_eq!((x, w), (16.0, 358.0));
    let blocks = rt.elements();
    let prose = blocks
        .iter()
        .find(|e| {
            e.text
                .as_deref()
                .is_some_and(|t| t.contains("https://example.com"))
        })
        .unwrap();
    assert!(prose.rect[2] <= w && prose.rect[3] >= 72.0);
    let code = blocks
        .iter()
        .find(|e| e.text.as_deref() == Some(&token))
        .unwrap();
    assert!(code.rect[2] > w && code.rect[3] < 30.0);
    assert!(rect(&rt, "scroll")[2] <= w);
    swipe(&mut rt, "scroll");
    assert!(rt.scroll_offset_f64("scroll").unwrap().0 > 0.0);
}

#[test]
fn touch_tray_pan_remove_and_send() {
    let mut rt = scene("composer-attachments", PHONE);
    for key in ["remove-hits", "retry-map", "attach", "send"] {
        target(&rt, key);
    }
    swipe(&mut rt, "tray-b");
    rt.frame(0.3);
    assert!(rt.scroll_offset_f64("tray-b").unwrap().0 > 0.0);
    assert!(rt.state.model.requests.is_empty());
    tap(&mut rt, "remove-routes");
    assert_eq!(rt.state.model.draft().unwrap().attachments.len(), 2);
    assert!(rt.find("remove-routes").is_none());
    swipe(&mut rt, "tray-b");
    rt.frame(0.3);
    tap(&mut rt, "remove-map");
    assert_eq!(rt.state.model.draft().unwrap().attachments.len(), 1);
    tap(&mut rt, "send");
    assert!(
        matches!(rt.state.model.requests.last(),Some((_,derby_ui::draft::Request::Send{blob_ids,..})) if blob_ids.len()==1)
    );
}

#[test]
fn silks_updates_live_in_nodes_and_survives_resize() {
    let mut rt = scene("sidebar-selected", PHONE);
    tap(&mut rt, "nav-nodes");
    assert!(rt.find("Color scheme").is_some());
    for segment in rt
        .elements()
        .into_iter()
        .filter(|e| e.key.as_deref().is_some_and(|v| v.starts_with("segment")))
    {
        assert!(segment.rect[2] >= 44.0 && segment.rect[3] >= 44.0);
    }
    let [x, y, w, h] = rect(&rt, "Accent");
    tap_at(&mut rt, x + w * 0.375, y + h / 2.0);
    assert_eq!(rt.state.appearance().accent, derby_theme::Accent::RaceGreen);
    for width in [820.0, 1024.0, 390.0] {
        rt.set_viewport((width, 844.0), 1.0);
        rt.frame(0.3);
        assert!(rt.find("Color scheme").is_some());
        assert!(rt.find("nav-nodes").is_some());
    }
    tap(&mut rt, "nav-sessions");
    assert!(rt.find("message").is_some());
}

#[test]
fn real_insets_keep_composer_and_status_inside_safe_bounds() {
    for (size, insets, keyboard) in [
        (PHONE, [47.0, 0.0, 34.0, 0.0], 300.0),
        ((844.0, 390.0), [0.0, 44.0, 21.0, 44.0], 110.0),
    ] {
        let mut rt = scene("composer-working", size);
        rt.set_safe_area(insets);
        for inset in [0.0, keyboard, 0.0] {
            rt.set_keyboard_inset(inset);
            rt.frame(0.3);
            let [top, right, bottom, left] = insets;
            let [x, y, w, h] = rect(&rt, "composer");
            let strip = rt
                .elements()
                .into_iter()
                .find(|el| el.label.as_deref() == Some("Workspace"))
                .unwrap()
                .rect;
            assert!(
                x >= left && y >= top && x + w <= size.0 - right && y + h <= strip[1],
                "{size:?} {inset}: {x} {y} {w} {h} {strip:?}"
            );
            let bar = if size.0 < 720.0 { 56.0 } else { 0.0 };
            assert_eq!(strip[1] + strip[3], size.1 - bottom.max(inset) - bar);
            assert!(rect(&rt, "session-actions")[1] >= top);
            for key in [
                "attach",
                "send",
                "segment0",
                "segment1",
                "segment2",
                "message",
                "session-actions",
            ] {
                target(&rt, key);
            }
        }
    }
}

fn room_ui(size: (f32, f32)) -> Ui {
    let mut state = State::default();
    room_scene(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime(size, Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

#[test]
fn phone_room_add_agent_bar_delete_dialog_and_compact_targets_fit_viewport() {
    let mut rt = room_ui(PHONE);
    rt.set_safe_area([47.0, 0.0, 34.0, 0.0]);
    rt.frame(0.3);

    assert!(
        !rt.accessibility_json().to_string().contains("Alt+↑↓"),
        "desktop hotkey hints must stay hidden on touch viewports"
    );

    tap(&mut rt, "room-actions");
    tap(&mut rt, "room-menu-add-agent");
    assert_eq!(focus(&rt), "input");
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("\"name\":\"New agent name\"")
    );
    for keyboard in [0.0, 300.0] {
        rt.set_keyboard_inset(keyboard);
        rt.frame(0.3);
        let [bx, _, bw, _] = rect(&rt, "room-add-head-bar");
        assert!(
            bx >= 0.0 && bx + bw <= PHONE.0,
            "add-head bar overflowed horizontally at keyboard={keyboard}: {bx} + {bw}"
        );
        let [_, cy, _, ch] = rect(&rt, "room-composer");
        let strip = rt
            .elements()
            .into_iter()
            .find(|el| el.label.as_deref() == Some("Workspace"))
            .unwrap()
            .rect;
        assert!(
            cy + ch <= strip[1],
            "room-composer pushed past status strip at keyboard={keyboard}: {cy}+{ch} > {}",
            strip[1]
        );
    }

    // With keyboard open, compact target button replaces the chip row and opens the target dialog.
    tap(&mut rt, "room-target-compact");
    assert!(rt.find("room-compact-targets-popover").is_some());
    tap(&mut rt, "room-compact-target-beta");
    assert!(rt.find("room-compact-targets-popover").is_none());

    // Close add-agent bar via its compact Cancel button and verify modal delete dialog.
    rt.set_keyboard_inset(0.0);
    rt.frame(0.3);
    tap(&mut rt, "room-add-head-cancel");
    assert!(rt.find("room-add-head-bar").is_none());
    tap(&mut rt, "room-actions");
    tap(&mut rt, "room-delete");
    assert_eq!(focus(&rt), "room-delete-cancel");
    assert!(rt.find("room-delete-confirm").is_some());
    tap(&mut rt, "room-delete-cancel");
    assert!(rt.find("room-delete-confirm").is_none());
}

#[test]
fn phone_back_to_room_bottom_nav_and_room_share_text_preserve_room() {
    let mut rt = room_ui(PHONE);
    let room_id = rt.state.model.selected_room_id().unwrap().to_owned();
    let shared = rt
        .state
        .model
        .room_share_text(&room_id)
        .expect("room_share_text should format watched room events");
    assert!(shared.starts_with("Rollout room\n\n"));
    assert!(shared.contains("You: Plan the rollout for the new cache."));
    assert!(shared.contains("alpha: I’ll inspect the build first."));
    assert!(shared.contains("alpha: Running the test suite…"));
    assert!(
        !shared.contains("<|room:"),
        "shared room transcript must strip internal room tokens: {shared}"
    );

    // Drill into an agent's session from the compact room menu, then return via back-to-room.
    tap(&mut rt, "room-actions");
    tap(&mut rt, "room-menu-agents");
    assert_eq!(focus(&rt), "room-agent-open-alpha");
    tap(&mut rt, "room-agent-open-alpha");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    target(&rt, "back-to-room");
    tap(&mut rt, "back-to-room");
    assert_eq!(rt.state.model.view(), ActiveView::Room);

    // Bottom-bar Sessions tab returns to the open multi-agent room from Nodes / NewSession.
    tap(&mut rt, "nav-nodes");
    assert_eq!(rt.state.model.view(), ActiveView::Nodes);
    tap(&mut rt, "nav-sessions");
    assert_eq!(rt.state.model.view(), ActiveView::Room);
    assert!(rt.find("drawer").is_none());

    // Opening Work for a different project and tapping Back to sessions selects that project's session.
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "work-quarry");
    assert_eq!(rt.state.model.view(), ActiveView::Work);
    tap(&mut rt, "back-sessions");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("quarry")
    );
}

#[test]
fn phone_new_session_multi_agent_compact_targets_and_model_popover_fit() {
    let mut rt = room_ui(PHONE);
    tap(&mut rt, "nav-new");
    assert_eq!(rt.state.model.view(), ActiveView::NewSession);
    tap(&mut rt, "new-session-add-agent");
    rt.set_keyboard_inset(360.0);
    rt.frame(0.3);

    target(&rt, "new-session-target-compact");
    tap(&mut rt, "new-session-target-compact");
    assert!(rt.find("new-session-compact-targets-popover").is_some());
    assert_eq!(focus(&rt), "new-session-compact-target-all");
    tap(&mut rt, "new-session-compact-target-0");
    assert!(rt.find("new-session-compact-targets-popover").is_none());

    // Model popover clamps within narrow phone width.
    rt.set_keyboard_inset(0.0);
    rt.frame(0.3);
    tap(&mut rt, "new-room-head-0-model");
    let [mx, _, mw, _] = rect(&rt, "new-model-popover");
    assert!(
        mx >= 0.0 && mx + mw <= PHONE.0,
        "new-model-popover overflowed phone width: {mx} + {mw}"
    );
}

#[test]
fn phone_promote_bar_and_medium_header_buttons_keep_touch_targets() {
    let mut rt = room_ui(PHONE);
    tap(&mut rt, "open-sessions");
    tap(&mut rt, "session-a");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    tap(&mut rt, "session-actions");
    tap(&mut rt, "menu-add-agent");
    assert_eq!(focus(&rt), "input");
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("\"name\":\"New agent name\"")
    );

    rt.set_safe_area([47.0, 0.0, 34.0, 0.0]);
    rt.set_keyboard_inset(300.0);
    rt.frame(0.3);
    let [bx, _, bw, _] = rect(&rt, "session-promote-bar");
    assert!(
        bx >= 0.0 && bx + bw <= PHONE.0,
        "session-promote-bar overflowed horizontally: {bx} + {bw}"
    );
    let [_, cy, _, ch] = rect(&rt, "composer");
    let strip = rt
        .elements()
        .into_iter()
        .find(|el| el.label.as_deref() == Some("Workspace"))
        .unwrap()
        .rect;
    assert!(
        cy + ch <= strip[1],
        "composer pushed past status strip while promoting: {cy}+{ch} > {}",
        strip[1]
    );

    // On Layout::Medium (iPad portrait), header action buttons keep >= 44pt touch targets.
    let mut tablet = room_ui((820.0, 1180.0));
    tap(&mut tablet, "session-a");
    let [_, _, _, add_h] = rect(&tablet, "session-add-agent");
    assert!(add_h >= 44.0, "session-add-agent height on Medium: {add_h}");
    tap(&mut tablet, "room-rm-01ARZ3NDEKTSV4RRFFQ69G5FA0");
    tap(&mut tablet, "room-agents-trigger");
    tap(&mut tablet, "room-agent-open-alpha");
    let [_, _, _, back_h] = rect(&tablet, "back-to-room");
    assert!(back_h >= 44.0, "back-to-room height on Medium: {back_h}");
}
