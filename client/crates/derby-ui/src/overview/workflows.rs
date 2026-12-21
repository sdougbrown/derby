use super::*;

/// Workflow instances read from the configured root. Read-only.
#[derive(Default)]
pub struct Workflows {
    pub load: Load,
}

pub(super) fn view(_s: &State, _frame: Frame, workflows: &Workflows, style: WorkStyle) -> El {
    let mut body = col().w_full().gap(12.0);
    if let Some(message) = workflows.load.message() {
        body = body.child(failure(style, message));
    }
    body.child(muted(style, "Workflows read from the configured root."))
}
