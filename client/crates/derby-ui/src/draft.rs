//! Session-local editor and fixture submission boundary.
use rune::TextEdit;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, serde::Serialize)]
#[serde(rename_all = "snake_case")]
pub enum MessageMode {
    #[default]
    Steer,
    FollowUp,
    Interrupt,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Request {
    Send {
        mode: Option<MessageMode>,
        text: String,
    },
}

#[derive(Default)]
pub struct Draft {
    pub edit: TextEdit,
    pub mode: MessageMode,
    sending: bool,
}

impl Draft {
    pub fn sending(&self) -> bool {
        self.sending
    }

    pub fn sendable(&self) -> bool {
        !self.sending && !self.edit.is_composing() && !self.edit.text.trim().is_empty()
    }

    pub(crate) fn send(&mut self, working: bool) -> Option<Request> {
        if !self.sendable() {
            return None;
        }
        self.sending = true;
        Some(Request::Send {
            mode: working.then_some(self.mode),
            text: self.edit.text.clone(),
        })
    }
}
