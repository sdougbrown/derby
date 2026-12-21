//! The overview's reads and writes. There is no change stream, so every tab
//! reads on its own clock while it is visible and stops when it is hidden.
use super::LiveHost;
use super::work::{Failure, Pending};
use crate::overview::{Attention, Load, Overview, Tab};
use derby_wire::CallResult;
use derby_wire::Method;
use rune::Tx;
use serde_json::json;

/// The hub has no change stream; the attention list is a timed poll.
const ATTENTION_EVERY: f64 = 15.0;

#[derive(Default)]
pub(crate) struct Poller {
    attention: Option<Pending>,
    due: Option<f64>,
    visible: bool,
}

impl Poller {
    pub(crate) fn reset(&mut self) {
        *self = Self::default();
    }

    pub(crate) fn poll(
        &mut self,
        host: &LiveHost,
        overview: &mut Overview,
        now: f64,
        tx: &mut Tx,
    ) -> bool {
        let visible = overview.tab == Tab::Attention;
        if visible != self.visible {
            self.visible = visible;
            self.due = visible.then_some(now);
        }
        if visible {
            return self.attention(host, &mut overview.attention, now, tx);
        }
        false
    }

    fn attention(
        &mut self,
        host: &LiveHost,
        attention: &mut Attention,
        now: f64,
        tx: &mut Tx,
    ) -> bool {
        let mut changed = false;
        if let Some(mut pending) = self.attention.take() {
            match pending.poll() {
                None => self.attention = Some(pending),
                Some(reply) => {
                    receive(attention, reply);
                    self.due = Some(now + ATTENTION_EVERY);
                    changed = true;
                }
            }
        }
        if self.attention.is_some() {
            return changed;
        }
        let due = *self.due.get_or_insert(now);
        if attention.load == Load::Refresh || now >= due {
            attention.load = Load::Loading;
            self.attention = Some(host.request(Method::AvenorConversations, json!({})));
            return true;
        }
        tx.wake_after(std::time::Duration::from_secs_f64((due - now).max(0.0)));
        changed
    }
}

fn receive(attention: &mut Attention, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorConversations(result)) => {
            attention.source = Some(result.source.to_string());
            attention.hub_error = result.hub_error.map(|error| error.to_string());
            attention.rows = result.conversations;
            attention.load = Load::Ready;
        }
        Ok(_) => attention.load = Load::Ready,
        Err(failure) => attention.load = Load::Failed(failure.read().message()),
    }
}
