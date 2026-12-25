use derby_wire::derby::{AvenorRunsResult, AvenorRunsResultSupervisor};
use derby_wire::poo::{LiveLimitWait, LiveRun, LiveState, LiveStateFull};
use serde_json::Value;
use std::collections::BTreeMap;

#[derive(Debug, Default)]
pub struct Live {
    pub(crate) snapshot: Option<LiveState>,
    pub(crate) avenor: Option<AvenorStatus>,
    pub(crate) runs: Runs,
    pub(crate) hinted_rev: Option<i64>,
    pub(crate) fresh: bool,
    pub(crate) refresh: Refresh,
}

/// The latest `derby/avenor.runs` reply for one session. Display data only.
#[derive(Debug, Default)]
pub struct Runs {
    result: Option<AvenorRunsResult>,
    fresh: bool,
    error: Option<String>,
    /// This connection registered `watch: true` for the session.
    pub(crate) watching: bool,
    /// A change hint arrived while a pull was in flight.
    pub(crate) dirty: bool,
}

impl Runs {
    /// The run tree, when a supervisor answered for this session.
    pub fn tree(&self) -> Option<&AvenorRunsResult> {
        self.result
            .as_ref()
            .filter(|result| result.supervisor == AvenorRunsResultSupervisor::Available)
    }

    /// The tree arrived on the current connection.
    pub fn fresh(&self) -> bool {
        self.fresh
    }

    /// The last refused pull, for a view that wants to say why it is empty.
    pub fn error(&self) -> Option<&str> {
        self.error.as_deref()
    }

    pub(crate) fn accept(&mut self, result: AvenorRunsResult) {
        self.result = Some(result);
        self.fresh = true;
        self.error = None;
    }

    pub(crate) fn fail(&mut self, error: String) {
        self.fresh = false;
        self.error = Some(error);
        self.dirty = false;
    }

    /// A new connection must register its own watch and re-pull.
    pub(crate) fn reconnect(&mut self) {
        self.watching = false;
        self.fresh = false;
        self.dirty = false;
    }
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
    /// Wire order of `children` runtime IDs (preserving Avenor's natural sort).
    pub children_order: Vec<String>,
}

impl AvenorStatus {
    /// Children in the order Avenor published them (falling back to map order
    /// when constructed without `children_order`).
    pub fn ordered_children(&self) -> Option<Vec<&Value>> {
        let children = self.children.as_ref()?;
        if self.children_order.is_empty() {
            return Some(children.values().collect());
        }
        let mut out = Vec::with_capacity(children.len());
        let mut seen = std::collections::BTreeSet::new();
        for id in &self.children_order {
            if seen.insert(id.as_str())
                && let Some(child) = children.get(id)
            {
                out.push(child);
            }
        }
        for (id, child) in children {
            if seen.insert(id.as_str()) {
                out.push(child);
            }
        }
        Some(out)
    }
}

impl Live {
    pub fn snapshot(&self) -> Option<&LiveState> {
        self.snapshot.as_ref()
    }

    pub fn avenor(&self) -> Option<&AvenorStatus> {
        self.avenor.as_ref()
    }

    pub fn runs(&self) -> &Runs {
        &self.runs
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
                let mut children_order = Vec::new();
                let children = value.get("children").and_then(Value::as_array).map(|list| {
                    list.iter()
                        .filter_map(|child| {
                            let id: String = child.get("runtime_id")?.as_str()?.into();
                            children_order.push(id.clone());
                            Some((id, child.clone()))
                        })
                        .collect()
                });
                Some(AvenorStatus {
                    value,
                    children,
                    children_order,
                })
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

pub(crate) fn limit_wait(state: &LiveState) -> Option<&LiveLimitWait> {
    match state {
        LiveState::Full(s) => s.limit_wait.as_ref(),
        LiveState::Summary(s) => s.limit_wait.as_ref(),
        LiveState::Minimal(s) => s.limit_wait.as_ref(),
    }
}

pub(crate) fn model(state: &LiveState) -> Option<(&str, Option<&str>)> {
    match state {
        LiveState::Full(s) => Some((&s.model.chat, s.model.reasoning.as_deref())),
        LiveState::Summary(s) => Some((&s.model.chat, s.model.reasoning.as_deref())),
        LiveState::Minimal(_) => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn tree(supervisor: &str) -> AvenorRunsResult {
        serde_json::from_value(serde_json::json!({
            "session_id": "s",
            "supervisor": supervisor,
            "truncated": false,
            "runs": [],
        }))
        .unwrap()
    }

    #[test]
    fn only_an_available_supervisor_supplies_a_tree() {
        let mut runs = Runs::default();
        assert!(runs.tree().is_none());
        runs.accept(tree("none"));
        assert!(runs.tree().is_none());
        assert!(runs.fresh());
        runs.accept(tree("available"));
        assert!(runs.tree().is_some());
        assert!(runs.error().is_none());
    }

    #[test]
    fn a_refused_pull_keeps_the_last_tree_and_a_new_connection_re_pulls() {
        let mut runs = Runs::default();
        runs.accept(tree("available"));
        runs.watching = true;
        runs.dirty = true;
        runs.fail("Service unavailable. Try again in a moment.".into());
        assert!(runs.tree().is_some());
        assert!(!runs.fresh());
        assert!(runs.error().is_some());
        assert!(!runs.dirty);
        runs.reconnect();
        assert!(!runs.watching);
        assert!(!runs.fresh());
    }

    #[test]
    fn avenor_status_preserves_wire_child_order() {
        let state: LiveState = serde_json::from_value(serde_json::json!({
            "rev": 2,
            "admission": "idle",
            "session": {"id": "s", "mode": "logged", "records_dir": "logs", "working_dir": "work"},
            "model": {"chat": "m", "context_limit": 100},
            "context": {"limit": 100},
            "usage": {"cache_read": 0, "input": 0, "output": 0},
            "feeds": {
                "f1": {
                    "name": "avenor-status",
                    "kind": "state",
                    "status": "running",
                    "attempt": 1,
                    "value_rev": 2,
                    "value": {
                        "runs": {"running": 2, "blocked": 1, "unavailable": 0},
                        "nested_total": 0,
                        "children": [
                            {"runtime_id": "rt_2", "label": "second"},
                            {"runtime_id": "rt_10", "label": "tenth"}
                        ]
                    }
                }
            }
        }))
        .unwrap();
        let mut live = Live::default();
        live.replace(state);
        let avenor = live.avenor().unwrap();
        let ids: Vec<&str> = avenor
            .ordered_children()
            .unwrap()
            .into_iter()
            .map(|c| c["runtime_id"].as_str().unwrap())
            .collect();
        assert_eq!(ids, vec!["rt_2", "rt_10"]);
    }
}
