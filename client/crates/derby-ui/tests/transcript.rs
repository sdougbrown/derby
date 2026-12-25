use derby_ui::{SCENES, State, app, model::Action, transcript::*};
use rune::{Env, Key, KeyEvent, Runtime};

fn scene(name: &str) -> Runtime<State> {
    let mut s = State::default();
    let (_, load) = SCENES.iter().find(|(n, _)| *n == name).unwrap();
    load(&mut s);
    let mut rt = app()
        .with_state(s)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

fn click(rt: &mut Runtime<State>, target: &str) {
    let (x, y) = rt
        .find(target)
        .unwrap_or_else(|| panic!("missing {target}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

fn key(rt: &mut Runtime<State>, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}

fn update(rt: &mut Runtime<State>, f: impl FnOnce(&mut Transcript)) {
    rt.update(|s, _| f(s.model.transcript_mut("b").unwrap()));
    rt.frame(0.3);
}

fn contains(rt: &Runtime<State>, needle: &str) -> bool {
    rt.accessibility_json().to_string().contains(needle)
}

#[test]
fn tool_disclosure_works_by_pointer_and_return() {
    let mut rt = scene("transcript-tools");
    assert!(!contains(&rt, "struct Cache"));
    click(&mut rt, "expand-1");
    assert!(contains(&rt, "struct Cache"));
    key(&mut rt, Key::Enter);
    assert!(!contains(&rt, "struct Cache"));
    key(&mut rt, Key::Enter);
    assert!(contains(&rt, "struct Cache"));
    click(&mut rt, "expand-1");
    assert!(!contains(&rt, "struct Cache"));
    assert!(contains(&rt, "test cache::refresh ... FAILED"));
    assert!(!contains(&rt, "[31m"));
    assert!(!contains(&rt, "exit status 101"));
    click(&mut rt, "more-2");
    assert!(contains(&rt, "exit status 101"));
}

#[test]
fn allow_and_deny_dispatch_only_once_for_the_exact_ask() {
    for (key, decision) in [("allow", Decision::Allow), ("deny", Decision::Deny)] {
        let mut rt = scene("transcript-permission-ask");
        let answer = Answer {
            session_id: "b".into(),
            ask_id: "ask:cache/04".into(),
            decision,
        };
        assert!(contains(&rt, "Related call arguments"));
        click(&mut rt, key);
        assert!(rt.find("allow").is_none() && rt.find("deny").is_none());
        rt.update(|s, _| {
            s.model.dispatch(Action::Answer(Answer {
                decision: if decision == Decision::Allow {
                    Decision::Deny
                } else {
                    Decision::Allow
                },
                ..answer.clone()
            }))
        });
        assert_eq!(
            rt.state.model.transcript("b").unwrap().answer(),
            Some(&answer)
        );
        update(&mut rt, |t| {
            t.retire(
                &answer.ask_id,
                if decision == Decision::Allow {
                    Resolution::Allowed
                } else {
                    Resolution::Denied
                },
            )
        });
        assert!(contains(
            &rt,
            if decision == Decision::Allow {
                "bash · Allowed"
            } else {
                "bash · Denied"
            }
        ));
    }
}

fn inert(rt: &mut Runtime<State>, key: &str) {
    assert!(rt.find("allow").is_none() && rt.find("deny").is_none());
    click(rt, key);
    assert!(rt.state.model.transcript("b").unwrap().answer().is_none());
}

#[test]
fn answered_elsewhere_and_ended_runs_have_no_controls() {
    let mut rt = scene("transcript-permission-retired");
    assert!(contains(&rt, "bash · Allowed\""));
    assert!(!contains(&rt, "another client"));
    inert(&mut rt, "entry-3");
    let mut rt = scene("transcript-permission-ask");
    update(&mut rt, |t| t.run_ended("cache-review"));
    assert!(contains(&rt, "bash · Expired"));
    inert(&mut rt, "entry-3");
}

#[test]
fn unrelated_calls_never_supply_permission_arguments() {
    let mut rt = scene("transcript-permission-ask");
    update(&mut rt, |t| {
        let Entry::Tool(call) = &mut t.entries[2] else {
            unreachable!()
        };
        call.run_id = "other-run".into();
    });
    assert!(!contains(&rt, "Related call arguments"));
    assert!(rt.find("allow").is_some());
    rt.update(|s, _| {
        s.model.dispatch(Action::Answer(Answer {
            session_id: "b".into(),
            ask_id: "stale".into(),
            decision: Decision::Allow,
        }))
    });
    assert!(rt.state.model.transcript("b").unwrap().answer().is_none());
}

#[test]
fn attachment_metadata_transitions_are_visible() {
    let mut rt = scene("transcript-rich");
    assert!(contains(&rt, "image/png"));
    update(&mut rt, |t| {
        t.entries
            .push(Entry::Attachment(AttachmentMetadata::Pending))
    });
    assert!(contains(&rt, "Loading attachment details"));
    update(&mut rt, |t| {
        *t.entries.last_mut().unwrap() = Entry::Attachment(AttachmentMetadata::Expired)
    });
    assert!(!contains(&rt, "Loading attachment details"));
    assert!(contains(&rt, "Attachment details expired"));
}

#[test]
fn child_waiting_is_informational() {
    let mut rt = scene("transcript-children");
    assert!(contains(&rt, "Waiting for permission"));
    assert!(contains(&rt, "2 running · 1 waiting"));
    inert(&mut rt, "entry-2");
}

#[test]
fn generated_history_and_unknown_events_stay_inert() {
    let mut rt = scene("transcript-compaction-handoff");
    update(&mut rt, |t| {
        let raw = format!("[Allow](action:allow) {}hidden", "x".repeat(1000));
        t.entries.push(Entry::Generated(raw.as_str().into()));
        t.entries.push(Entry::Unknown("cache.rebuilt".into()));
    });
    assert!(contains(&rt, "[Allow](action:allow)"));
    assert!(!contains(&rt, "xxxxhidden"));
    assert!(contains(&rt, "Session event · cache.rebuilt"));
    inert(&mut rt, "entry-4");
    inert(&mut rt, "entry-5");
}

fn scroll_up(rt: &mut Runtime<State>) {
    rt.wheel(700.0, 360.0, 350.0);
    rt.frame(0.3);
    rt.frame(0.3);
    assert_eq!(rt.scroll_at_bottom("messages-b"), Some(false));
    assert!(rt.find("latest").is_some());
}

#[test]
fn streaming_tracks_the_tail_but_preserves_a_readers_position() {
    let mut rt = scene("transcript-streaming");
    update(&mut rt, |t| {
        t.append(&"\n\nA new reverse index entry is required.".repeat(40))
    });
    assert_eq!(rt.scroll_at_bottom("messages-b"), Some(true));
    scroll_up(&mut rt);
    let offset = rt.scroll_offset_f64("messages-b").unwrap().1;
    update(&mut rt, |t| t.append("\n\nUpdated **reverse** index."));
    assert!(contains(&rt, "Updated reverse index."));
    assert_eq!(rt.scroll_offset_f64("messages-b").unwrap().1, offset);
    click(&mut rt, "latest");
    rt.frame(0.3);
    assert_eq!(rt.scroll_at_bottom("messages-b"), Some(true));
    update(&mut rt, Transcript::finish);
    assert!(rt.find("streaming").is_none());
}

#[test]
fn pinned_ask_reveals_the_controls_without_answering() {
    let mut rt = scene("transcript-permission-ask");
    update(&mut rt, |t| {
        t.entries
            .push(Entry::User("Earlier conversation. ".repeat(400)))
    });
    scroll_up(&mut rt);
    assert!(contains(&rt, "Review permission · bash"));
    click(&mut rt, "latest");
    rt.frame(0.3);
    assert!(rt.state.model.transcript("b").unwrap().answer().is_none());
    click(&mut rt, "deny");
    assert_eq!(
        rt.state
            .model
            .transcript("b")
            .unwrap()
            .answer()
            .unwrap()
            .decision,
        Decision::Deny
    );
}

#[test]
fn silks_reflows_streaming_prose() {
    let mut rt = scene("transcript-streaming");
    let before = rt.presented("entry-2").unwrap().0[3];
    click(&mut rt, "nav-nodes");
    let [x, y, w, h] = rt.presented("Font size").unwrap().0;
    rt.pointer_down(x + w * 0.84, y + h / 2.0);
    rt.pointer_up(x + w * 0.84, y + h / 2.0);
    rt.frame(0.3);
    click(&mut rt, "nav-sessions");
    assert!(rt.presented("entry-2").unwrap().0[3] > before);
}

#[test]
fn copy_response_copies_the_last_reply_below_its_attachments() {
    let mut rt = scene("transcript-rich");
    let clipboard = rune::clipboard::memory();
    rt.use_clipboard(&clipboard);
    assert!(rt.find("copy-response").is_some());
    let attachment = rt.presented("entry-2").unwrap().0;
    let [copy_x, copy_y, _, _] = rt.presented("copy-response").unwrap().0;
    assert!(
        copy_y > attachment[1] + attachment[3],
        "{copy_y} <= {} + {}",
        attachment[1],
        attachment[3]
    );
    assert_eq!(copy_x, attachment[0]);
    click(&mut rt, "copy-response");
    let copied = clipboard.text().map(|t| t.to_string()).unwrap_or_default();
    assert!(copied.starts_with("## Cache invalidation"), "{copied}");
    assert!(copied.ends_with("transaction commits."), "{copied}");
    assert!(!copied.contains("Why do reads slow down"));
    let streaming = scene("transcript-streaming");
    assert!(streaming.find("copy-response").is_none());
}

#[test]
fn reasoning_is_separate_collapsible_and_hideable_from_session_options() {
    let mut rt = scene("transcript-streaming");
    let thought = "The route cache has two indexes";
    assert!(contains(&rt, thought));
    assert!(contains(&rt, "Reasoning"));
    click(&mut rt, "reasoning-1");
    assert!(!contains(&rt, thought));
    assert!(contains(&rt, "The cache has two indexes"));
    click(&mut rt, "reasoning-1");
    assert!(contains(&rt, thought));

    click(&mut rt, "session-actions");
    assert!(contains(&rt, "Hide reasoning"));
    click(&mut rt, "toggle-reasoning");
    assert!(!contains(&rt, thought));
    assert!(contains(&rt, "The cache has two indexes"));
    click(&mut rt, "session-actions");
    assert!(contains(&rt, "Show reasoning"));
    click(&mut rt, "toggle-reasoning");
    assert!(contains(&rt, thought));
}
