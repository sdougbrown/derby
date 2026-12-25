use derby_ui::{SCENES, State, app, draft::*, model::Primary};
use rune::{Env, Ime, Key, KeyEvent, Runtime, TouchPhase};

type Ui = Runtime<State>;
fn scene(name: &str, width: f32) -> Ui {
    let mut state = State::default();
    let (_, load) = SCENES.iter().find(|(n, _)| *n == name).unwrap();
    load(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime((width, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}
fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}
fn key(rt: &mut Ui, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}
fn contains(rt: &Ui, text: &str) -> bool {
    rt.accessibility_json().to_string().contains(text)
}
fn element(rt: &Ui, key: &str) -> rune::ElementInfo {
    rt.elements()
        .into_iter()
        .find(|el| el.key.as_deref() == Some(key))
        .unwrap_or_else(|| panic!("missing {key}"))
}
fn draft(rt: &Ui) -> &Draft {
    rt.state.model.draft().unwrap()
}
fn update(rt: &mut Ui, f: impl FnOnce(&mut Draft)) {
    rt.update(|s, _| f(s.model.draft_mut("b").unwrap()));
    rt.frame(0.3);
}
fn clear_draft(rt: &mut Ui) {
    rt.update(|s, _| {
        let d = s.model.draft_mut("b").unwrap();
        d.edit = rune::TextEdit::default();
        d.edit.focused = true;
    });
    rt.frame(0.3);
}
fn image(upload: Upload) -> Attachment {
    Attachment {
        local_id: "screenshot".into(),
        filename: "Screenshot.png".into(),
        size_bytes: 457,
        upload,
    }
}

#[test]
fn enter_sends_once_and_locks_until_accepted() {
    let mut rt = scene("sidebar-selected", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("Hello".into()));
    key(&mut rt, Key::Enter);
    key(&mut rt, Key::Enter);
    key(&mut rt, Key::Text("oops".into()));
    assert_eq!(
        rt.state.model.requests,
        [(
            "b".into(),
            Request::Send {
                mode: None,
                text: "Hello".into(),
                blob_ids: vec![]
            }
        )]
    );
    assert_eq!(draft(&rt).edit.text, "Hello");
    assert!(element(&rt, "send").disabled);
    assert!(contains(&rt, "Sending") && contains(&rt, "busy"));
    update(&mut rt, |d| d.update(Status::Accepted));
    assert!(draft(&rt).edit.text.is_empty());
    assert!(element(&rt, "send").disabled);
}

#[test]
fn shift_enter_grows_upward_and_ime_owns_return() {
    let mut rt = scene("sidebar-selected", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("First".into()));
    let before = element(&rt, "message").rect;
    let mut shift = KeyEvent::from(Key::Enter);
    shift.mods.shift = true;
    rt.key(shift);
    rt.frame(0.3);
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "First\n");
    assert!(element(&rt, "message").rect[1] < before[1]);
    rt.ime(Ime::Preedit("nihon".into(), Some((0, 5)), vec![]));
    rt.frame(0.3);
    assert!(draft(&rt).edit.is_composing());
    key(&mut rt, Key::Enter);
    assert!(rt.state.model.requests.is_empty());
    rt.ime(Ime::Commit("日本".into()));
    rt.frame(0.3);
    key(&mut rt, Key::Escape);
    assert!(element(&rt, "transcript").focused);
    assert_eq!(draft(&rt).edit.text, "First\n日本");
}

#[test]
fn multiline_paste_becomes_an_atomic_pill_and_submits_expanded() {
    let mut rt = scene("sidebar-selected", 1280.0);
    click(&mut rt, "message");
    rt.paste("keep\r\nthis");
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "[Pasted 2 lines]");
    assert_eq!(draft(&rt).edit.pills().count(), 1);
    key(&mut rt, Key::Text(" between ".into()));
    rt.paste("and\nthis\ntoo");
    rt.frame(0.3);
    key(&mut rt, Key::Text(" after".into()));
    assert_eq!(
        draft(&rt).edit.text,
        "[Pasted 2 lines] between [Pasted 3 lines] after"
    );
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests,
        [(
            "b".into(),
            Request::Send {
                mode: None,
                text: "keep\nthis between and\nthis\ntoo after".into(),
                blob_ids: vec![]
            }
        )]
    );
}

#[test]
fn typing_paste_lookalikes_stay_literal_and_delete_removes_a_pill_whole() {
    let mut rt = scene("sidebar-selected", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("[Pasted 2 lines] ".into()));
    rt.paste("one\ntwo");
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "[Pasted 2 lines] [Pasted 2 lines]");
    assert_eq!(draft(&rt).edit.pills().count(), 1);
    key(&mut rt, Key::Backspace);
    assert_eq!(draft(&rt).edit.text, "[Pasted 2 lines] ");
    assert_eq!(draft(&rt).edit.pills().count(), 0);
    rt.paste("single line");
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "[Pasted 2 lines] single line");
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests,
        [(
            "b".into(),
            Request::Send {
                mode: None,
                text: "[Pasted 2 lines] single line".into(),
                blob_ids: vec![]
            }
        )]
    );
}

fn composer_with_history() -> Ui {
    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    rt.update(|s, _| {
        let transcript = s.model.transcript_mut("b").unwrap();
        transcript.append(&"Earlier message.\n\n".repeat(80));
        transcript.finish();
    });
    rt.frame(0.3);
    click(&mut rt, "message");
    rt
}

fn transcript_y(rt: &Ui) -> f64 {
    rt.scroll_offset_f64("messages-b").unwrap().1
}

#[test]
fn draft_edges_scroll_by_step_or_page_without_moving_focus() {
    let mut rt = composer_with_history();
    let bottom = transcript_y(&rt);
    key(&mut rt, Key::Up);
    let step = bottom - transcript_y(&rt);
    assert!(step > 0.0);
    key(&mut rt, Key::PageUp);
    assert!(bottom - transcript_y(&rt) > 2.0 * step);
    key(&mut rt, Key::PageDown);
    assert_eq!(transcript_y(&rt), bottom - step);
    key(&mut rt, Key::Down);
    assert_eq!(rt.scroll_at_bottom("messages-b"), Some(true));
    key(&mut rt, Key::Text("draft".into()));
    assert_eq!(draft(&rt).edit.text, "draft");
    let mut select = KeyEvent::from(Key::Up);
    select.mods.shift = true;
    rt.key(select);
    rt.frame(0.3);
    assert_eq!(transcript_y(&rt), bottom);
}

#[test]
fn arrows_move_through_hard_and_soft_lines_before_scrolling_history() {
    let mut rt = composer_with_history();
    update(&mut rt, |d| d.edit.insert("one\ntwo\nthree"));
    let bottom = transcript_y(&rt);
    key(&mut rt, Key::Up);
    assert_eq!(draft(&rt).edit.range(), (7, 7));
    key(&mut rt, Key::Up);
    assert_eq!(transcript_y(&rt), bottom);
    key(&mut rt, Key::Up);
    let above = transcript_y(&rt);
    assert!(above < bottom);
    key(&mut rt, Key::Down);
    key(&mut rt, Key::Down);
    assert_eq!(transcript_y(&rt), above);
    key(&mut rt, Key::Down);
    assert_eq!(transcript_y(&rt), bottom);

    clear_draft(&mut rt);
    key(&mut rt, Key::Text("word ".repeat(90)));
    let bottom = transcript_y(&rt);
    let end = draft(&rt).edit.range();
    key(&mut rt, Key::Up);
    assert!(draft(&rt).edit.range() < end);
    assert_eq!(transcript_y(&rt), bottom);
    key(&mut rt, Key::PageUp);
    assert_eq!(transcript_y(&rt), bottom);
    assert_eq!(draft(&rt).edit.range(), (0, 0));
    key(&mut rt, Key::PageUp);
    let above = transcript_y(&rt);
    assert!(above < bottom);
    key(&mut rt, Key::PageDown);
    assert_eq!(draft(&rt).edit.range(), end);
    assert_eq!(transcript_y(&rt), above);
}

#[test]
fn completion_owns_both_arrows_until_dismissed() {
    let mut rt = composer_with_history();
    key(&mut rt, Key::PageUp);
    let above = transcript_y(&rt);
    key(&mut rt, Key::Text("/".into()));
    key(&mut rt, Key::Down);
    assert_eq!(transcript_y(&rt), above);
    key(&mut rt, Key::Up);
    assert_eq!(transcript_y(&rt), above);
    key(&mut rt, Key::Escape);
    key(&mut rt, Key::Down);
    assert!(transcript_y(&rt) > above);
}

#[test]
fn slash_and_inline_popups_filter_complete_and_submit_skills() {
    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("/".into()));
    assert!(contains(&rt, "/release-checklist") && contains(&rt, "Run the release checklist."));
    key(&mut rt, Key::Up);
    key(&mut rt, Key::Enter);
    assert_eq!(draft(&rt).edit.text, "/force-tags");
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests,
        [(
            "b".into(),
            Request::Send {
                mode: None,
                text: "/force-tags".into(),
                blob_ids: vec![]
            }
        )]
    );

    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("/rel fix".into()));
    assert!(contains(&rt, "Run the release checklist."));
    assert!(!contains(&rt, "Rewrite the release tags."));
    key(&mut rt, Key::Enter);
    assert_eq!(draft(&rt).edit.text, "/release-checklist fix");
    assert!(rt.state.model.requests.is_empty());
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests[0].1,
        Request::Send {
            mode: None,
            text: "/release-checklist fix".into(),
            blob_ids: vec![]
        }
    );

    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("ask /rel".into()));
    assert!(contains(&rt, "Run the release checklist."));
    key(&mut rt, Key::Tab);
    assert_eq!(draft(&rt).edit.text, "ask /release-checklist");
    assert!(rt.find("completion").is_none());
    key(&mut rt, Key::Text(" now".into()));
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests[0].1,
        Request::Send {
            mode: None,
            text: "ask /release-checklist now".into(),
            blob_ids: vec![]
        }
    );
}

#[test]
fn tapping_a_completion_option_accepts_it() {
    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("ask /re".into()));
    click(&mut rt, "completion-option-/release-checklist");
    assert_eq!(draft(&rt).edit.text, "ask /release-checklist");
    assert!(rt.find("completion").is_none());
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests[0].1,
        Request::Send {
            mode: None,
            text: "ask /release-checklist".into(),
            blob_ids: vec![]
        }
    );
}

#[test]
fn completion_esc_dismisses_without_cancelling_the_run_and_reopens_on_a_new_word() {
    let mut rt = scene("composer-completion-working", 1280.0);
    assert!(rt.state.model.working());
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("/re".into()));
    assert!(contains(&rt, "Run the release checklist."));
    key(&mut rt, Key::Escape);
    assert!(rt.state.model.working());
    assert_eq!(draft(&rt).edit.text, "/re");
    assert!(rt.find("completion").is_none());
    key(&mut rt, Key::Text("l".into()));
    assert!(rt.find("completion").is_none());
    for _ in 0..4 {
        key(&mut rt, Key::Backspace);
    }
    key(&mut rt, Key::Text("/".into()));
    assert!(contains(&rt, "Run the release checklist."));
}

#[test]
fn mentions_are_bold_and_colorized_using_the_shared_rules() {
    let mut rt = scene("composer-completion", 1280.0);
    clear_draft(&mut rt);
    click(&mut rt, "message");
    key(
        &mut rt,
        Key::Text(
            "run release-checklist and /force-tags, not \"release-checklist\" or `force-tags`"
                .into(),
        ),
    );
    let marks = draft(&rt).edit.marks();
    let bolded: Vec<&str> = marks
        .iter()
        .filter(|m| m.mark == rune::Mark::Bold)
        .map(|m| &draft(&rt).edit.text[m.start..m.end])
        .collect();
    let colored: Vec<&str> = marks
        .iter()
        .filter(|m| matches!(m.mark, rune::Mark::Color(_)))
        .map(|m| &draft(&rt).edit.text[m.start..m.end])
        .collect();
    assert_eq!(bolded, ["release-checklist", "/force-tags"]);
    assert_eq!(colored, ["release-checklist", "/force-tags"]);
}

#[test]
fn pasted_local_file_becomes_a_pill_and_lands_in_attachments() {
    use derby_ui::model::{Action, Model, Session};
    let base = std::env::temp_dir().join(format!("derby-paste-file-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&base);
    let work = base.join("work");
    std::fs::create_dir_all(&work).unwrap();
    let source = base.join("shot.png");
    std::fs::write(&source, "png").unwrap();
    let work_str = work.to_string_lossy().into_owned();
    let mut rt = app()
        .with_state(State::default())
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.update(|s, _| {
        s.model = Model::load(
            vec![],
            vec![Session {
                id: "b".into(),
                title: "Test".into(),
                project_id: None,
                harness: None,
                placement: None,
                room_id: None,
                can_fork: false,
                working_dir: work_str.clone(),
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
            }],
            Default::default(),
        );
        s.model.dispatch(Action::Select("b".into()));
    });
    rt.frame(0.0);
    click(&mut rt, "message");
    rt.paste(source.to_string_lossy().into_owned());
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "[shot.png]");
    assert_eq!(draft(&rt).edit.pills().count(), 1);
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests[0].1,
        Request::Send {
            mode: None,
            text: "[Pasted file: attachments/shot.png]".into(),
            blob_ids: vec![]
        }
    );
    assert_eq!(
        std::fs::read(work.join("attachments/shot.png")).unwrap(),
        b"png"
    );
    assert_eq!(
        std::fs::read_to_string(work.join("attachments/.gitignore")).unwrap(),
        "*\n"
    );
    drop(rt);
    let _ = std::fs::remove_dir_all(&base);
}

#[test]
fn ctrl_j_inserts_a_newline_without_sending() {
    let mut rt = scene("sidebar-selected", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("First".into()));
    let mut ctrl_j = KeyEvent::from(Key::Command('j'));
    ctrl_j.mods.ctrl = true;
    rt.key(ctrl_j);
    rt.frame(0.3);
    assert_eq!(draft(&rt).edit.text, "First\n");
    assert!(rt.state.model.requests.is_empty());
    key(&mut rt, Key::Text("Second".into()));
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.requests[0].1,
        Request::Send {
            mode: None,
            text: "First\nSecond".into(),
            blob_ids: vec![]
        }
    );
}

#[test]
fn fresh_prompt_and_each_run_mode_send_only_ordered_references() {
    for mode in [
        None,
        Some(MessageMode::Steer),
        Some(MessageMode::Interrupt),
        Some(MessageMode::FollowUp),
    ] {
        let mut rt = scene(
            if mode.is_some() {
                "transcript-streaming"
            } else {
                "sidebar-selected"
            },
            1280.0,
        );
        let first = "upl_1234567890abcdef";
        let second = "upl_abcdef0123456789";
        let ids = [second, first, second];
        update(&mut rt, |d| {
            for (index, id) in ids.iter().enumerate() {
                d.attachments.push(Attachment {
                    local_id: index.to_string(),
                    ..image(Upload::Ready {
                        blob_id: id.to_string(),
                    })
                });
            }
        });
        match mode {
            None => assert!(rt.find("message-mode").is_none()),
            Some(MessageMode::Interrupt) => click(&mut rt, "segment2"),
            Some(MessageMode::FollowUp) => {
                click(&mut rt, "segment0");
                key(&mut rt, Key::Right);
            }
            _ => (),
        }
        click(&mut rt, "send");
        assert_eq!(
            rt.state.model.requests,
            [(
                "b".into(),
                Request::Send {
                    mode,
                    text: String::new(),
                    blob_ids: ids.map(String::from).to_vec()
                }
            )]
        );
        update(&mut rt, |d| d.update(Status::Accepted));
        assert!(draft(&rt).attachments.is_empty());
    }
}

#[test]
fn working_composer_turns_send_into_stop_and_escape_stops_the_run() {
    let mut rt = scene("transcript-streaming", 1280.0);
    assert!(rt.state.model.working());
    assert!(rt.find("stop").is_some() && rt.find("send").is_none());
    assert_eq!(element(&rt, "stop").label.as_deref(), Some("Stop"));
    click(&mut rt, "stop");
    assert!(!rt.state.model.working());
    assert!(rt.find("stop").is_none() && rt.find("send").is_some());

    let mut rt = scene("transcript-streaming", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("follow up".into()));
    assert!(rt.state.model.working());
    assert!(rt.find("stop").is_none() && rt.find("send").is_some());
    key(&mut rt, Key::Escape);
    assert!(!rt.state.model.working());
    assert_eq!(draft(&rt).edit.text, "follow up");
    key(&mut rt, Key::Text("!".into()));
    assert_eq!(draft(&rt).edit.text, "follow up!");
}

#[test]
fn every_unready_upload_explains_and_blocks_both_send_paths() {
    for (upload, reason) in [
        (Upload::Uploading, "Uploading"),
        (Upload::NeedsReupload, "Expired"),
        (Upload::Failed, "Upload failed"),
        (Upload::Unsupported, "Model doesn’t accept images"),
    ] {
        let mut rt = scene("composer-typing", 1280.0);
        update(&mut rt, |d| d.attachments.push(image(upload)));
        assert!(contains(&rt, reason));
        assert!(element(&rt, "send").disabled);
        click(&mut rt, "send");
        click(&mut rt, "message");
        key(&mut rt, Key::Enter);
        assert!(rt.state.model.requests.is_empty());
    }
}

#[test]
fn add_reupload_retry_and_remove_target_the_local_image() {
    for (upload, action) in [
        (
            Upload::NeedsReupload,
            AttachmentAction::Reupload("screenshot".into()),
        ),
        (Upload::Failed, AttachmentAction::Retry("screenshot".into())),
    ] {
        let mut rt = scene("composer-typing", 1280.0);
        click(&mut rt, "attach");
        update(&mut rt, |d| d.attachments.push(image(upload)));
        click(&mut rt, "retry-screenshot");
        assert!(contains(&rt, "Uploading"));
        click(&mut rt, "remove-screenshot");
        assert!(draft(&rt).attachments.is_empty() && draft(&rt).sendable());
        assert_eq!(
            rt.state.model.requests,
            [
                AttachmentAction::Add,
                action,
                AttachmentAction::Remove("screenshot".into())
            ]
            .map(|a| ("b".into(), Request::Attachment(a)))
        );
    }
}

#[test]
fn refusal_retains_input_until_explicit_send_or_removal() {
    let mut rt = scene("composer-refused", 1280.0);
    assert!(contains(&rt, "This model doesn't accept images"));
    assert!(element(&rt, "send").disabled);
    let original = draft(&rt).edit.text.clone();
    for (reason, msg) in [
        (Refusal::SubmissionConflict, "Submission conflict"),
        (Refusal::InvalidParams, "Invalid message"),
        (
            Refusal::Server {
                code: Some("busy_now".into()),
            },
            "busy_now",
        ),
    ] {
        update(&mut rt, |d| d.update(Status::Refused(reason)));
        assert!(contains(&rt, msg));
        assert_eq!(draft(&rt).edit.text, original);
        assert_eq!(draft(&rt).attachments.len(), 1);
        assert!(!element(&rt, "send").disabled);
        assert!(rt.state.model.requests.is_empty());
    }
    click(&mut rt, "send");
    assert_eq!(rt.state.model.requests.len(), 1);
    update(&mut rt, |d| {
        d.update(Status::Refused(Refusal::UnsupportedAttachment))
    });
    click(&mut rt, "remove-hits");
    assert!(draft(&rt).sendable());
    assert_eq!(draft(&rt).edit.text, original);
}

#[test]
fn delivery_unknown_requires_explicit_resend_or_confirmed_discard() {
    for discard in [false, true] {
        let mut rt = scene("composer-uncertain", 1280.0);
        let original = draft(&rt).edit.text.clone();
        assert!(contains(&rt, "Delivery unknown"));
        for key in ["send", "remove-hits", "attach"] {
            assert!(rt.find(key).is_none());
        }
        click(&mut rt, "message");
        key(&mut rt, Key::Text("oops".into()));
        key(&mut rt, Key::Enter);
        click(&mut rt, "discard");
        click(&mut rt, "cancel-discard");
        assert!(rt.state.model.requests.is_empty());
        assert_eq!(draft(&rt).edit.text, original);
        if discard {
            click(&mut rt, "discard");
            click(&mut rt, "confirm-discard");
            assert_eq!(
                rt.state.model.requests,
                [("b".into(), Request::Discard("cache-check".into()))]
            );
            assert!(draft(&rt).edit.text.is_empty());
        } else {
            click(&mut rt, "resend");
            assert_eq!(
                rt.state.model.requests,
                [("b".into(), Request::Resend("cache-check".into()))]
            );
        }
    }
}

#[test]
fn reconciliation_must_report_unknown_before_resend() {
    let mut rt = scene("composer-uncertain", 1280.0);
    for resolution in [
        Resolution::Unconfirmed,
        Resolution::SessionMissing,
        Resolution::Unknown,
    ] {
        update(&mut rt, |d| {
            d.update(Status::Uncertain {
                submission_id: "cache-check".into(),
                resolution,
            })
        });
        assert_eq!(
            rt.find("resend").is_some(),
            resolution == Resolution::Unknown
        );
        assert!(rt.state.model.requests.is_empty());
    }
}

#[test]
fn permission_outranks_send_and_new_is_only_primary_without_a_selection() {
    let mut rt = scene("composer-idle", 1280.0);
    assert_eq!(rt.state.model.primary(), Some(Primary::New));
    assert!(element(&rt, "send").disabled);
    click(&mut rt, "nav-new");
    click(&mut rt, "new-session-input");
    key(&mut rt, Key::Text("Start".into()));
    click(&mut rt, "new-session-send");
    assert_eq!(rt.state.model.primary(), None);
    let mut rt = scene("transcript-permission-ask", 1280.0);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("Test".into()));
    assert_eq!(rt.state.model.primary(), Some(Primary::Allow));
    click(&mut rt, "allow");
    assert_eq!(rt.state.model.primary(), Some(Primary::Send));
    click(&mut rt, "session-c");
    assert!(draft(&rt).edit.text.is_empty());
    click(&mut rt, "session-b");
    assert_eq!(draft(&rt).edit.text, "Test");
}

#[test]
fn touch_targets_and_safe_area_keep_the_tray_and_editor_reachable() {
    let mut rt = scene("composer-working", 820.0);
    for name in [
        "attach", "send", "message", "segment0", "segment1", "segment2",
    ] {
        let [_, _, w, h] = element(&rt, name).rect;
        assert!(w >= 44.0 && h >= 44.0, "{name}: {w} x {h}");
    }
    let bottom = rt.find("send").unwrap().1;
    rt.set_safe_area([0.0, 0.0, 34.0, 0.0]);
    rt.frame(0.3);
    assert!((bottom - rt.find("send").unwrap().1 - 34.0).abs() < 1.0);
    rt.set_keyboard_inset(180.0);
    rt.frame(0.3);
    assert!((bottom - rt.find("send").unwrap().1 - 180.0).abs() < 1.0);
    let mut rt = scene("composer-attachments", 820.0);
    for name in ["remove-hits", "retry-map"] {
        let [_, _, w, h] = element(&rt, name).rect;
        assert!(w >= 44.0 && h >= 44.0, "{name}: {w} x {h}");
    }
    let (x, y) = rt.find("tray-b").unwrap();
    rt.touch(1, TouchPhase::Started, x + 100.0, y, 0.0);
    rt.touch(1, TouchPhase::Moved, x, y, 0.1);
    rt.touch(1, TouchPhase::Moved, x - 100.0, y, 0.2);
    rt.touch(1, TouchPhase::Ended, x - 100.0, y, 0.3);
    rt.frame(0.3);
    assert!(rt.scroll_offset_f64("tray-b").unwrap().0 > 0.0);
    assert!(rt.state.model.requests.is_empty());
}

#[test]
fn run_mode_control_is_right_aligned_beside_send() {
    let rt = scene("composer-working", 1280.0);
    let mode = element(&rt, "message-mode").rect;
    let send = element(&rt, "send").rect;
    assert!(mode[0] + mode[2] <= send[0], "{mode:?} {send:?}");
    assert!(send[0] - (mode[0] + mode[2]) <= 16.0, "{mode:?} {send:?}");
    let mode_mid = mode[1] + mode[3] / 2.0;
    let send_mid = send[1] + send[3] / 2.0;
    assert!((mode_mid - send_mid).abs() < 1.0, "{mode:?} {send:?}");
}
