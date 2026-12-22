use super::*;
use derby_theme::{CODE, HEADING};
use derby_wire::derby;

/// Workflow instances read from the configured root. Read-only.
#[derive(Default)]
pub struct Workflows {
    /// The root the host reports, even when it is unavailable.
    pub root: String,
    pub available: bool,
    pub items: Vec<derby::AvenorWorkflowSummary>,
    pub load: Load,
    pub detail: Option<WorkflowDetail>,
}

pub struct WorkflowDetail {
    pub workflow_id: String,
    pub snapshot: Option<derby::AvenorWorkflowDetail>,
    pub events: Vec<derby::AvenorWorkflowEvent>,
    /// The highest event sequence read so far.
    pub latest: u64,
    pub load: Load,
}

impl WorkflowDetail {
    pub(crate) fn new(workflow_id: String) -> Self {
        Self {
            workflow_id,
            snapshot: None,
            events: vec![],
            latest: 0,
            load: Load::Idle,
        }
    }
}

fn time(at: Option<&derby::Timestamp>) -> String {
    at.map(|at| at.0.format("%-d %b %Y, %H:%M UTC").to_string())
        .unwrap_or_default()
}

fn short(id: &str) -> String {
    match id.char_indices().nth(8) {
        Some((at, _)) => format!("{}…", &id[..at]),
        None => id.to_owned(),
    }
}

fn state_color(state: &str, style: WorkStyle) -> rune::Color {
    match state {
        "done" | "satisfied" | "succeeded" | "completed" => style.done,
        "failed" | "cancelled" => style.failed,
        "running" | "active" | "working" => style.waiting,
        _ => style.header,
    }
}

fn state_rank(state: &str) -> u8 {
    match state {
        "done" | "satisfied" | "succeeded" | "completed" => 0,
        "running" | "active" | "working" => 1,
        "failed" | "cancelled" => 3,
        _ => 2,
    }
}

pub(super) fn view(s: &State, frame: Frame, workflows: &Workflows, style: WorkStyle) -> El {
    let body = match &workflows.detail {
        Some(detail) => detail_view(frame, detail, style),
        None => list(s, frame, workflows, style),
    };
    col().w_full().key("workflow-tab").child(body)
}

fn list(s: &State, frame: Frame, workflows: &Workflows, style: WorkStyle) -> El {
    let k = frame.k;
    let mut body = col().w_full().key("workflow-list").gap(8.0);
    if let Some(message) = workflows.load.message() {
        body = body.child(failure(style, message));
    }
    if let Some(line) = empty_state(s, workflows, style) {
        return body.child(line);
    }
    if workflows.items.is_empty() && workflows.load == Load::Ready {
        body = body.child(muted(
            style,
            &format!("No workflows under {}.", workflows.root),
        ));
    }
    if !workflows.items.is_empty() {
        body = body.child(
            row()
                .w_full()
                .h(style.row_height)
                .center_y()
                .gap(8.0)
                .px(8.0)
                .child(muted(style, "Workflow").grow(1.0))
                .child(muted(style, "Template").w(184.0))
                .child(muted(style, "State").w(120.0))
                .child(muted(style, "Updated").w(184.0)),
        );
        body = body.child(rule(style));
    }
    for workflow in &workflows.items {
        let id = workflow.workflow_id.to_string();
        let target = id.clone();
        let template = format!("{}@{}", workflow.template_id, workflow.template_version);
        let mut states: Vec<_> = workflow.node_counts.iter().collect();
        states.sort_by_key(|(state, _)| (state_rank(state), *state));
        let counts: Vec<String> = states
            .into_iter()
            .map(|(state, count)| format!("{count} {state}"))
            .collect();
        body = body.child(
            col()
                .w_full()
                .key(format!("workflow-{id}"))
                .role("button")
                .label(format!(
                    "{}, {template}, {}, {}",
                    short(&id),
                    workflow.state,
                    counts.join(", ")
                ))
                .focusable(true)
                .press_on_return()
                .min_h(style.row_height)
                .py(6.0)
                .px(8.0)
                .gap(2.0)
                .radius(k.radius.md)
                .focus_ring(1.0, -1.0, k.c.bg_accent)
                .hover_fill(k.c.hover)
                .child(
                    row()
                        .w_full()
                        .center_y()
                        .gap(8.0)
                        .child(
                            text(short(&id))
                                .font(k.text(CODE))
                                .color(k.c.text_base)
                                .shrink(),
                        )
                        .child(
                            text(&template)
                                .font(style.cell)
                                .color(style.header)
                                .w(184.0),
                        )
                        .child(
                            row()
                                .w(120.0)
                                .center_y()
                                .gap(6.0)
                                .child(
                                    el().size(6.0, 6.0)
                                        .radius(3.0)
                                        .fill(state_color(&workflow.state, style))
                                        .a11y_hidden(),
                                )
                                .child(
                                    text(&workflow.state)
                                        .font(style.cell)
                                        .color(k.c.text_base)
                                        .truncate(),
                                ),
                        )
                        .child(muted(style, &time(workflow.updated_at.as_ref())).w(184.0)),
                )
                .child(muted(style, &counts.join("  ·  ")).font(k.ty.small).wrap())
                .on_press(move |s: &mut State| {
                    if let Some(workflows) = s.model.overview_mut().map(|o| &mut o.workflows) {
                        workflows.detail = Some(WorkflowDetail::new(target.clone()));
                    }
                }),
        );
    }
    body
}

/// The empty state a host without a workflow root carries.
fn empty_state(s: &State, workflows: &Workflows, style: WorkStyle) -> Option<El> {
    let configured = s
        .model
        .avenor()
        .is_some_and(|capability| capability.workflows);
    if !configured {
        return Some(muted(
            style,
            "No workflow root is configured for this host. Set avenor.workflow_root in derby's config.",
        ));
    }
    if workflows.available || workflows.load != Load::Ready {
        return None;
    }
    let root = if workflows.root.is_empty() {
        "the configured root"
    } else {
        &workflows.root
    };
    Some(muted(
        style,
        &format!("Workflows are unavailable: {root} cannot be read."),
    ))
}

fn detail_view(frame: Frame, detail: &WorkflowDetail, style: WorkStyle) -> El {
    let k = frame.k;
    let mut body = col().w_full().key("workflow-detail").gap(12.0);
    body = body.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                rune_kit_core::Button::new("Back")
                    .variant(rune_kit_core::ButtonVariant::Ghost)
                    .on_press(|s: &mut State| {
                        if let Some(workflows) = s.model.overview_mut().map(|o| &mut o.workflows) {
                            workflows.detail = None;
                        }
                    })
                    .build(k)
                    .key("workflow-back")
                    .press_on_return(),
            )
            .child(
                text(short(&detail.workflow_id))
                    .font(k.text(HEADING))
                    .color(k.c.text_base)
                    .shrink(),
            )
            .children(detail.snapshot.as_ref().map(|snapshot| {
                text(format!(
                    "{}@{}",
                    snapshot.template_id, snapshot.template_version
                ))
                .font(style.cell)
                .color(style.header)
            })),
    );
    if let Some(message) = detail.load.message() {
        body = body.child(failure(style, message));
    }
    let Some(snapshot) = &detail.snapshot else {
        return body;
    };
    body = body.child(
        row()
            .w_full()
            .center_y()
            .gap(8.0)
            .child(
                row()
                    .gap(6.0)
                    .center_y()
                    .child(
                        el().size(6.0, 6.0)
                            .radius(3.0)
                            .fill(state_color(&snapshot.state, style))
                            .a11y_hidden(),
                    )
                    .child(text(&snapshot.state).font(style.cell).color(k.c.text_base)),
            )
            .child(muted(style, &format!("revision {}", snapshot.revision)))
            .children(
                snapshot
                    .terminal_outcome
                    .as_deref()
                    .map(|outcome| muted(style, outcome)),
            )
            .child(row().grow(1.0))
            .child(muted(style, &time(snapshot.updated_at.as_ref()))),
    );
    body = body.child(rule(style));
    body = body.child(section(style, "Nodes"));
    if snapshot.nodes.is_empty() {
        body = body.child(muted(style, "No nodes yet."));
    }
    for node in &snapshot.nodes {
        let id = node.node_id.to_string();
        let state = node.state.as_deref().unwrap_or("—");
        body = body.child(
            row()
                .w_full()
                .key(format!("workflow-node-{id}"))
                .role("group")
                .label(format!("{id}, {state}, {} attempts", node.attempt_count))
                .min_h(style.row_height)
                .center_y()
                .gap(8.0)
                .px(8.0)
                .child(text(&id).font(k.text(CODE)).color(k.c.text_base).shrink())
                .child(
                    row()
                        .gap(6.0)
                        .center_y()
                        .child(
                            el().size(6.0, 6.0)
                                .radius(3.0)
                                .fill(state_color(state, style))
                                .a11y_hidden(),
                        )
                        .child(text(state).font(style.cell).color(k.c.text_base)),
                )
                .child(muted(
                    style,
                    &format!(
                        "{} attempt{}",
                        node.attempt_count,
                        if node.attempt_count == 1 { "" } else { "s" }
                    ),
                ))
                .children(node.latest_attempt_state.as_deref().map(|last| {
                    text(last)
                        .font(style.cell)
                        .color(style.header)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate()
                })),
        );
    }
    if !snapshot.gates.is_empty() {
        body = body.child(section(style, "Gates"));
    }
    for gate in &snapshot.gates {
        let id = gate.gate_id.to_string();
        body = body.child(
            row()
                .w_full()
                .key(format!("workflow-gate-{id}"))
                .role("group")
                .label(format!("{id}, {}", gate.state))
                .min_h(style.row_height)
                .center_y()
                .gap(8.0)
                .px(8.0)
                .child(text(&id).font(k.text(CODE)).color(k.c.text_base).shrink())
                .child(
                    row()
                        .gap(6.0)
                        .center_y()
                        .child(
                            el().size(6.0, 6.0)
                                .radius(3.0)
                                .fill(state_color(&gate.state, style))
                                .a11y_hidden(),
                        )
                        .child(text(&gate.state).font(style.cell).color(k.c.text_base)),
                )
                .children(gate.outcome.as_deref().map(|outcome| muted(style, outcome))),
        );
    }
    body = body.child(rule(style));
    body = body.child(section(style, "Events"));
    if detail.events.is_empty() {
        return body.child(muted(style, "No events yet."));
    }
    for event in &detail.events {
        let kind = event.kind.to_string();
        body = body.child(
            col()
                .w_full()
                .key(format!("workflow-event-{}", event.sequence))
                .role("group")
                .label(format!("{}, {kind}", event.sequence))
                .py(4.0)
                .px(8.0)
                .gap(2.0)
                .child(
                    row()
                        .w_full()
                        .center_y()
                        .gap(8.0)
                        .child(muted(style, &format!("#{}", event.sequence)))
                        .child(text(&kind).font(style.cell).color(k.c.text_base).shrink())
                        .children(event.node_id.as_deref().map(|node| muted(style, node)))
                        .child(row().grow(1.0))
                        .child(muted(style, &time(event.at.as_ref()))),
                )
                .children(event.detail.as_deref().map(|line| {
                    text(line)
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .wrap_anywhere()
                })),
        );
    }
    body
}
