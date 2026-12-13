use derby_wire::poo::{LiveRun, LiveState, LiveStateFull};
use serde_json::Value;
use std::collections::BTreeMap;

#[derive(Debug, Default)]
pub struct Live {
    pub(crate) snapshot: Option<LiveState>,
    pub(crate) avenor: Option<AvenorStatus>,
    pub(crate) hinted_rev: Option<i64>,
    pub(crate) fresh: bool,
    pub(crate) refresh: Refresh,
}

#[derive(Debug, Default, PartialEq, Eq)]
pub(crate) enum Refresh {
    #[default]
    Ready,
    RetryDue,
    TooLarge(Option<i64>),
    Refused,
}

#[derive(Debug)]
pub struct AvenorStatus {
    /// The opaque feed value (including legacy totals and any partial-list metadata).
    pub value: Value,
    /// `None` means no child list was supplied; consumers can still show totals.
    pub children: Option<BTreeMap<String, Value>>,
}

impl Live {
    pub fn snapshot(&self) -> Option<&LiveState> {
        self.snapshot.as_ref()
    }

    pub fn avenor(&self) -> Option<&AvenorStatus> {
        self.avenor.as_ref()
    }

    pub fn hinted_rev(&self) -> Option<i64> {
        self.hinted_rev
    }

    pub fn applied_rev(&self) -> Option<i64> {
        self.snapshot.as_ref().map(rev)
    }

    /// A stale or fitted snapshot is display data, not evidence of completion.
    pub fn authoritative(&self) -> Option<&LiveStateFull> {
        match self.confirmed_snapshot()? {
            LiveState::Full(state) if state.truncated != Some(true) => Some(state),
            _ => None,
        }
    }

    pub(crate) fn confirmed_snapshot(&self) -> Option<&LiveState> {
        self.snapshot()
            .filter(|_| self.fresh && self.hinted_rev <= self.applied_rev())
    }

    pub(crate) fn replace(&mut self, state: LiveState) {
        self.avenor = match &state {
            LiveState::Full(full) => full.feeds.as_ref().and_then(|feeds| {
                let value = feeds
                    .values()
                    .filter(|feed| feed.name == "avenor-status")
                    .filter_map(|feed| feed.value.as_ref().map(|value| (feed.value_rev, value)))
                    .max_by_key(|(rev, _)| *rev)?
                    .1
                    .clone();
                let children = value.get("children").and_then(Value::as_array).map(|list| {
                    list.iter()
                        .filter_map(|child| {
                            Some((child.get("runtime_id")?.as_str()?.into(), child.clone()))
                        })
                        .collect()
                });
                Some(AvenorStatus { value, children })
            }),
            _ => None,
        };
        self.snapshot = Some(state);
        self.fresh = true;
    }
}

pub(crate) fn rev(state: &LiveState) -> i64 {
    match state {
        LiveState::Full(s) => s.rev,
        LiveState::Summary(s) => s.rev,
        LiveState::Minimal(s) => s.rev,
    }
}

pub(crate) fn session_id(state: &LiveState) -> &str {
    match state {
        LiveState::Full(s) => &s.session.id,
        LiveState::Summary(s) => &s.session.id,
        LiveState::Minimal(s) => &s.session.id,
    }
}

pub(crate) fn run(state: &LiveState) -> Option<&LiveRun> {
    match state {
        LiveState::Full(s) => s.run.as_ref(),
        LiveState::Summary(s) => s.run.as_ref(),
        LiveState::Minimal(s) => s.run.as_ref(),
    }
}

pub(crate) fn model(state: &LiveState) -> Option<(&str, Option<&str>)> {
    match state {
        LiveState::Full(s) => Some((&s.model.chat, s.model.reasoning.as_deref())),
        LiveState::Summary(s) => Some((&s.model.chat, s.model.reasoning.as_deref())),
        LiveState::Minimal(_) => None,
    }
}
