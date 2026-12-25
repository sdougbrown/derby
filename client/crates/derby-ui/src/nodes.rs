//! The Nodes view: connected places, the active node's capabilities and the
//! Appearance (Silks) controls, all inside the main pane.
use crate::{Frame, State};
use derby_theme::{HEADING, yellow};
use rune::{El, Tx, col, row, text};

pub(crate) fn action_button(
    frame: Frame,
    key: &str,
    label: &str,
    primary: bool,
    press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let k = frame.k;
    let button = row()
        .key(key)
        .role("button")
        .label(label)
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, 1.0, k.c.bg_accent)
        .center()
        .min_h(derby_theme::TOUCH)
        .min_w(derby_theme::TOUCH)
        .px(12.0)
        .radius(k.radius.md)
        .press_offset(0.0, 1.0)
        .child(
            text(label)
                .font(k.ty.ui_medium)
                .color(if primary {
                    derby_theme::on_yellow()
                } else {
                    k.c.text_base
                })
                .wrap(),
        )
        .on_press(press);
    if primary {
        button.fill(yellow())
    } else {
        button.hover(k.c.hover).press(k.c.pressed)
    }
}

pub(crate) fn warning(frame: Frame, message: &str) -> El {
    text(message)
        .role("alert")
        .font(frame.k.ty.ui)
        .color(frame.k.c.danger.fg)
        .wrap()
}

fn tool_line(name: &str, tool: &derby_wire::derby::NodeTool) -> (String, bool) {
    if !tool.detected {
        return (format!("{name} not detected"), false);
    }
    match &tool.version {
        Some(version) => (format!("{name} {version}"), true),
        None => (format!("{name} detected"), true),
    }
}

pub(crate) fn node_section(s: &State, f: Frame) -> Option<El> {
    let state = s.model.node_info()?;
    let k = f.k;
    let heading = row()
        .w_full()
        .center_y()
        .gap(8.0)
        .child(
            text("This node")
                .font(k.text(HEADING))
                .color(k.c.text_base)
                .grow(1.0),
        )
        .child(action_button(
            f,
            "node-refresh",
            "Refresh",
            false,
            |s, _| {
                s.model.refresh_node();
            },
        ));
    let mut list = col()
        .key("node-info")
        .w_full()
        .fill(k.c.layer_01)
        .border(1.0, k.c.border_base)
        .radius(k.radius.lg)
        .padding(16.0)
        .gap(12.0)
        .child(heading);
    let info = match state {
        derby_state::NodeInfoState::Loading => {
            return Some(
                list.child(
                    text("Loading node info…")
                        .key("node-loading")
                        .font(k.ty.ui)
                        .color(k.c.text_muted)
                        .wrap(),
                ),
            );
        }
        derby_state::NodeInfoState::Failed(message) => {
            return Some(list.child(warning(f, message).key("node-error")));
        }
        derby_state::NodeInfoState::Ready(info) => info,
    };
    list = list
        .child(
            text(format!(
                "{} · {} {}",
                info.node.hostname, info.node.os, info.node.arch
            ))
            .font(k.ty.ui)
            .color(k.c.text_muted)
            .wrap(),
        )
        .child(
            text(format!("Derby {}", info.node.derbyd_version))
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .truncate(),
        );
    for harness in &info.harnesses {
        let is_poo = harness.id.as_str() == "poo";
        if !harness.supported && !harness.detected && !is_poo {
            continue;
        }
        let mut label = harness.id.as_str().to_owned();
        if let Some(version) = &harness.version {
            label.push_str(" · ");
            label.push_str(version);
        }
        if !harness.detected || !harness.supported {
            let reason = harness
                .reason
                .as_ref()
                .map(|reason| reason.as_str())
                .unwrap_or(if harness.detected {
                    "not yet supported"
                } else {
                    "not detected"
                });
            label.push_str(" · ");
            label.push_str(reason);
        }
        list = list.child(
            text(label)
                .key(format!("node-harness-{}", harness.id.as_str()))
                .font(if harness.supported {
                    k.ty.ui_medium
                } else {
                    k.ty.ui
                })
                .color(if harness.supported && harness.detected {
                    k.c.text_base
                } else {
                    k.c.text_muted
                })
                .truncate(),
        );
    }
    let (avenor, avenor_on) = tool_line("Avenor", &info.avenor);
    list = list.child(
        text(avenor)
            .key("node-avenor")
            .font(k.ty.ui)
            .color(if avenor_on {
                k.c.text_base
            } else {
                k.c.text_muted
            })
            .truncate(),
    );
    let (paddock, paddock_on) = tool_line("Paddock", &info.paddock);
    list = list.child(
        text(paddock)
            .key("node-paddock")
            .font(k.ty.ui)
            .color(if paddock_on {
                k.c.text_base
            } else {
                k.c.text_muted
            })
            .truncate(),
    );
    if !info.placements.is_empty() {
        list = list.child(
            text("Placements")
                .font(k.ty.small_medium)
                .color(k.c.text_muted),
        );
        for placement in &info.placements {
            let id = placement.id.as_str();
            let label = if placement.description.is_empty() {
                id.to_owned()
            } else {
                format!("{id} · {}", placement.description)
            };
            let placement_row = row()
                .key(format!("node-placement-{id}"))
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text(label)
                        .font(k.ty.ui)
                        .color(k.c.text_base)
                        .grow(1.0)
                        .truncate(),
                );
            list = list.child(if placement.paddock {
                placement_row.child(
                    text("Paddock")
                        .font(k.ty.small_medium)
                        .color(k.c.text_muted)
                        .px(6.0)
                        .py(3.0)
                        .radius(k.radius.md)
                        .border(1.0, k.c.border_base),
                )
            } else {
                placement_row
            });
        }
    }
    if let Some(error) = &info.placements_error {
        list = list.child(
            text(error.as_str())
                .key("node-placements-error")
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .wrap(),
        );
    }
    if let Some(error) = &info.room_error {
        list =
            list.child(warning(f, &format!("Rooms unavailable: {error}")).key("node-room-error"));
    }
    if let Some(usage) = crate::usage::section(
        s,
        f,
        crate::usage::Keys {
            container: "node-usage",
            refresh: "node-usage-refresh",
            label: "Usage",
        },
        true,
    ) {
        list = list.child(usage);
    }
    Some(list)
}

pub fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let header = if frame.compact() {
        crate::sidebar::compact_header(s, frame)
    } else {
        row().h(52.0).w_full().center_y().px(12.0).gap(8.0)
    };
    let header = header.key("nodes-header").child(
        text("Nodes")
            .font(k.text(HEADING))
            .color(k.c.text_base)
            .grow(1.0)
            .min_w(0.0)
            .truncate(),
    );
    let mut body = col().w_full().max_w(derby_theme::COLUMN).gap(16.0);
    #[cfg(not(target_arch = "wasm32"))]
    if let Some(places) = crate::launch::places(s, frame) {
        body = body.child(
            places
                .fill(k.c.layer_01)
                .border(1.0, k.c.border_base)
                .radius(k.radius.lg)
                .padding(16.0),
        );
    }
    if let Some(node) = node_section(s, frame) {
        body = body.child(node);
    }
    body = body.child(
        crate::silks::section(s, frame)
            .fill(k.c.layer_01)
            .border(1.0, k.c.border_base)
            .radius(k.radius.lg)
            .padding(16.0),
    );
    col()
        .key("main")
        .label("Nodes")
        .w_full()
        .h_full()
        .fill(k.c.bg_base)
        .child(header)
        .child(
            col()
                .key("nodes-scroll")
                .scroll(Default::default())
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .px(gutter)
                .py(gutter)
                .child(row().w_full().center().child(body)),
        )
}

#[cfg(test)]
mod tests {
    use crate::{State, app, model::Action};
    use rune::{Env, Runtime};

    fn node_info(room_error: Option<&str>) -> derby_state::NodeInfoState {
        let mut info = serde_json::json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"}
            ],
            "avenor": {"detected": true, "version": "v0.59.0"},
            "paddock": {"detected": false},
            "placements": [],
            "probed_at": "2026-12-22T12:00:00Z"
        });
        if let Some(error) = room_error {
            info["room_error"] = error.into();
        }
        derby_state::NodeInfoState::Ready(Box::new(serde_json::from_value(info).unwrap()))
    }

    #[test]
    fn nodes_without_a_launcher_shows_node_info_and_appearance() {
        let mut state = State::default();
        state.model.node_info = Some(node_info(None));
        state.model.dispatch(Action::OpenNodes);
        let mut rt: Runtime<State> = app()
            .with_state(state)
            .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
        rt.frame(0.0);
        assert!(rt.find("node-info").is_some());
        assert!(rt.find("node-harness-poo").is_some());
        assert!(rt.find("node-room-error").is_none());
        assert!(rt.find("Color scheme").is_some());
        assert!(rt.find("appearance").is_some());
    }

    #[test]
    fn nodes_show_room_startup_failure() {
        let mut state = State::default();
        state.model.node_info = Some(node_info(Some("missing meta.json")));
        state.model.dispatch(Action::OpenNodes);
        let mut rt: Runtime<State> = app()
            .with_state(state)
            .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
        rt.frame(0.0);
        assert!(rt.find("node-room-error").is_some());
        assert!(
            rt.accessibility_json()
                .to_string()
                .contains("missing meta.json")
        );
    }

    #[test]
    fn nodes_show_agy_quota_usage_when_available() {
        let mut state = State::default();
        state.model.node_info = Some(node_info(None));
        state.model.harness_usage = Some(derby_state::HarnessUsageState::Ready(Box::new(
            serde_json::from_value(serde_json::json!({
                "harness": "agy",
                "groups": [{
                    "name": "Gemini Models",
                    "buckets": [{
                        "id": "gemini-weekly",
                        "name": "Weekly Limit Remaining",
                        "window": "weekly",
                        "remaining_fraction": 0.3441203534603119,
                        "reset_time": "2026-12-25T05:18:40Z"
                    }]
                }],
                "probed_at": "2026-12-22T12:00:00Z"
            }))
            .unwrap(),
        )));
        state.model.dispatch(Action::OpenNodes);
        let mut rt: Runtime<State> = app()
            .with_state(state)
            .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
        rt.frame(0.0);
        assert!(rt.find("node-usage").is_some());
        assert!(rt.find("node-usage-refresh").is_some());
        let tree = rt.accessibility_json().to_string();
        assert!(tree.contains("Gemini Models"), "{tree}");
        assert!(tree.contains("34%"), "{tree}");
    }
}
