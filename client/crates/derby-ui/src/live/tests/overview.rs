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

fn open_overview(ui: &mut Ui, p: &Peer) {
    open_avenor(ui, p);
    ui.frame(1.);
    click(ui, "overview");
}

#[test]
fn the_attention_poll_stops_when_its_tab_is_hidden() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_overview(&mut ui, &p);
    assert!(ui.state.model.overview().is_some(), "overview did not open");
    let first = p.wait_for("derby/avenor.conversations");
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
    ui.update(|s, _| {
        if let Some(overview) = s.model.overview_mut() {
            overview.tab = Tab::Workflows;
        }
    });
    ui.frame(1.);
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.conversations"),
        "switching tabs does not read the hidden list"
    );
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
