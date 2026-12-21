use super::*;

/// The groups board. The list is one hub page; a detail holds the pinned
/// summary, the roster and the post log for one group.
#[derive(Default)]
pub struct Groups {
    pub load: Load,
}

pub(super) fn view(_s: &State, _frame: Frame, groups: &Groups, style: WorkStyle) -> El {
    let mut body = col().w_full().gap(12.0);
    if let Some(message) = groups.load.message() {
        body = body.child(failure(style, message));
    }
    body.child(muted(style, "Group boards load from the Avenor hub."))
}
