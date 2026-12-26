//! Declarative Umpire form availability for the unified New Session screen.

use serde_json::{Map, Value, json};
use std::sync::OnceLock;
use umpire::{AvailabilityMap, FieldAvailability, Foul, Umpire, UmpireError};

const SCHEMA: &[u8] = include_bytes!("new_session.umpire.json");

pub const STALE_PLACEMENTS_REASON: &str =
    "Policy changed; placements are unavailable until the supervisor restarts.";

/// Current draft field values for the New Session form.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct NewSessionValues {
    pub agent_count: usize,
    pub worktree: String,
    pub new_worktree_name: String,
    pub new_worktree_branch: String,
    pub harness: String,
    pub model: Option<String>,
    pub reasoning: Option<String>,
    pub placement: Option<String>,
    pub room_name: String,
}

impl NewSessionValues {
    fn to_map(&self) -> Map<String, Value> {
        let count = self.agent_count.max(1);
        let mut map = Map::new();
        map.insert("agent_count".into(), json!(count));
        map.insert("worktree".into(), json!(self.worktree));
        map.insert("new_worktree_name".into(), json!(self.new_worktree_name));
        map.insert(
            "new_worktree_branch".into(),
            json!(self.new_worktree_branch),
        );
        map.insert("harness".into(), json!(self.harness));
        let model = self.model.as_deref().unwrap_or_default();
        map.insert("model_picker".into(), json!(model));
        map.insert("model_input".into(), json!(model));
        map.insert(
            "reasoning".into(),
            json!(self.reasoning.as_deref().unwrap_or_default()),
        );
        map.insert(
            "placement".into(),
            json!(self.placement.as_deref().unwrap_or_default()),
        );
        map.insert("placement_stale_notice".into(), json!(false));
        map.insert("agy_usage".into(), json!(false));
        map.insert("room_name".into(), json!(self.room_name));
        map.insert("room_dispatch".into(), json!(""));
        let heads = if count > 1 { count } else { 0 };
        map.insert(
            "room_heads".into(),
            Value::Array(vec![Value::Bool(true); heads]),
        );
        map
    }
}

/// Runtime host/project/catalog capabilities passed to Umpire as conditions.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct NewSessionConditions {
    pub rooms_supported: bool,
    pub project_has_worktrees: bool,
    pub has_harnesses: bool,
    pub available_harnesses: Vec<String>,
    pub agy_catalog_ready: bool,
    pub reasoning_levels: Vec<String>,
    pub has_placements: bool,
    pub placements_stale: bool,
    pub placement_ids: Vec<String>,
    pub has_agy_usage: bool,
}

impl NewSessionConditions {
    fn to_map(&self) -> Map<String, Value> {
        let mut map = Map::new();
        map.insert("rooms_supported".into(), json!(self.rooms_supported));
        map.insert(
            "project_has_worktrees".into(),
            json!(self.project_has_worktrees),
        );
        map.insert("has_harnesses".into(), json!(self.has_harnesses));
        map.insert(
            "available_harnesses".into(),
            json!(self.available_harnesses),
        );
        map.insert("agy_catalog_ready".into(), json!(self.agy_catalog_ready));
        map.insert(
            "has_reasoning_levels".into(),
            json!(!self.reasoning_levels.is_empty()),
        );
        map.insert("reasoning_levels".into(), json!(self.reasoning_levels));
        map.insert("has_placements".into(), json!(self.has_placements));
        map.insert("placements_stale".into(), json!(self.placements_stale));
        map.insert("placement_ids".into(), json!(self.placement_ids));
        map.insert("has_agy_usage".into(), json!(self.has_agy_usage));
        map
    }
}

/// Evaluated Umpire availability for the unified New Session screen.
#[derive(Clone, Debug)]
pub struct NewSessionFormView {
    availability: AvailabilityMap,
    rooms_supported: bool,
}

impl NewSessionFormView {
    pub fn field(&self, name: &str) -> Option<&FieldAvailability> {
        self.availability.get(name)
    }

    pub fn availability(&self) -> &AvailabilityMap {
        &self.availability
    }

    pub fn add_agent_visible(&self) -> bool {
        self.rooms_supported
    }

    pub fn multi_agent_fair(&self) -> bool {
        self.field("agent_count").is_none_or(|f| f.fair)
    }

    pub fn worktree_visible(&self) -> bool {
        self.field("worktree").is_some_and(|f| f.enabled)
    }

    pub fn new_worktree_inputs_visible(&self) -> bool {
        self.field("new_worktree_name").is_some_and(|f| f.enabled)
    }

    pub fn harness_visible(&self) -> bool {
        self.field("harness").is_some_and(|f| f.enabled)
    }

    pub fn harness_fair(&self) -> bool {
        self.field("harness").is_none_or(|f| f.fair)
    }

    pub fn model_picker_enabled(&self) -> bool {
        self.field("model_picker").is_some_and(|f| f.enabled)
    }

    pub fn model_input_enabled(&self) -> bool {
        self.field("model_input").is_some_and(|f| f.enabled)
    }

    pub fn reasoning_enabled(&self) -> bool {
        self.field("reasoning").is_some_and(|f| f.enabled)
    }

    pub fn reasoning_fair(&self) -> bool {
        self.field("reasoning").is_none_or(|f| f.fair)
    }

    pub fn placement_enabled(&self) -> bool {
        self.field("placement").is_some_and(|f| f.enabled)
    }

    pub fn placement_fair(&self) -> bool {
        self.field("placement").is_none_or(|f| f.fair)
    }

    /// The stale-policy reason when placement is otherwise applicable for this
    /// agent/harness/host and blocked solely by a stale supervisor policy.
    pub fn placement_stale_reason(&self) -> Option<&str> {
        if !self
            .field("placement_stale_notice")
            .is_some_and(|f| f.enabled)
        {
            return None;
        }
        let reason = self.field("placement")?.reason.as_str();
        (!reason.is_empty()).then_some(reason)
    }

    pub fn placement_section_visible(&self) -> bool {
        self.placement_enabled() || self.placement_stale_reason().is_some()
    }

    pub fn agy_usage_visible(&self) -> bool {
        self.field("agy_usage").is_some_and(|f| f.enabled)
    }

    pub fn multi_agent_sections_visible(&self) -> bool {
        self.field("room_heads").is_some_and(|f| f.enabled)
    }
}

/// Shared Umpire engine for the unified New Session form.
pub struct NewSessionForm {
    engine: Umpire,
}

impl NewSessionForm {
    pub fn new() -> Result<Self, UmpireError> {
        let schema = umpire::parse_schema(SCHEMA)?;
        let engine = Umpire::from_schema(schema)?;
        Ok(Self { engine })
    }

    pub fn global() -> &'static Self {
        static ENGINE: OnceLock<NewSessionForm> = OnceLock::new();
        ENGINE.get_or_init(|| Self::new().expect("new_session.umpire.json must be valid"))
    }

    pub fn evaluate(
        &self,
        values: &NewSessionValues,
        conditions: &NewSessionConditions,
    ) -> Result<NewSessionFormView, UmpireError> {
        let availability = self
            .engine
            .check(&values.to_map(), &conditions.to_map(), None)?;
        Ok(NewSessionFormView {
            availability,
            rooms_supported: conditions.rooms_supported,
        })
    }

    pub fn play(
        &self,
        before: &NewSessionFormView,
        after: &NewSessionFormView,
        values: &NewSessionValues,
    ) -> Vec<Foul> {
        self.engine
            .play(&before.availability, &after.availability, &values.to_map())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn base_values() -> NewSessionValues {
        NewSessionValues {
            agent_count: 1,
            worktree: "main".into(),
            harness: "poo".into(),
            ..Default::default()
        }
    }

    fn base_conditions() -> NewSessionConditions {
        NewSessionConditions {
            rooms_supported: true,
            project_has_worktrees: true,
            has_harnesses: true,
            available_harnesses: vec!["poo".into(), "agy".into(), "claude".into(), "codex".into()],
            agy_catalog_ready: true,
            reasoning_levels: vec!["low".into(), "medium".into(), "high".into()],
            has_placements: true,
            placements_stale: false,
            placement_ids: vec!["sandbox".into(), "plain".into()],
            has_agy_usage: true,
        }
    }

    #[test]
    fn schema_parses_and_drives_single_vs_multi_agent_and_worktree_fields() {
        let form = NewSessionForm::new().expect("schema must parse");
        let mut values = base_values();
        let conds = base_conditions();

        let view = form.evaluate(&values, &conds).unwrap();
        assert!(view.add_agent_visible());
        assert!(view.multi_agent_fair());
        assert!(view.worktree_visible());
        assert!(!view.new_worktree_inputs_visible());
        assert!(view.harness_visible());
        assert!(view.model_picker_enabled());
        assert!(!view.model_input_enabled());
        assert!(view.reasoning_enabled());
        assert!(!view.placement_section_visible());
        assert!(!view.agy_usage_visible());
        assert!(!view.multi_agent_sections_visible());

        // Creating a new worktree enables required name + optional branch.
        values.worktree = "new".into();
        let wt_view = form.evaluate(&values, &conds).unwrap();
        assert!(wt_view.new_worktree_inputs_visible());
        assert!(wt_view.field("new_worktree_name").unwrap().required);

        // Adding a second agent transitions to multi-agent sections while keeping worktrees.
        values.agent_count = 2;
        let multi_view = form.evaluate(&values, &conds).unwrap();
        assert!(multi_view.multi_agent_sections_visible());
        assert!(multi_view.worktree_visible());
        assert!(multi_view.new_worktree_inputs_visible());
        assert!(!multi_view.harness_visible());
        assert!(!multi_view.model_picker_enabled());
        assert!(!multi_view.reasoning_enabled());
        assert!(!multi_view.placement_section_visible());
    }

    #[test]
    fn agy_without_catalog_falls_back_from_picker_to_text_input() {
        let form = NewSessionForm::new().unwrap();
        let mut values = base_values();
        values.harness = "agy".into();
        let mut conds = base_conditions();
        conds.agy_catalog_ready = false;

        let view = form.evaluate(&values, &conds).unwrap();
        assert!(!view.model_picker_enabled());
        assert!(view.model_input_enabled());
        assert!(view.placement_enabled());
        assert!(view.agy_usage_visible());
    }

    #[test]
    fn stale_placements_disable_selection_with_umpire_reason_but_stay_visible_for_avenor_harnesses()
    {
        let form = NewSessionForm::new().unwrap();
        let mut values = base_values();
        values.harness = "claude".into();
        values.placement = Some("sandbox".into());
        let mut conds = base_conditions();
        conds.placements_stale = true;

        let view = form.evaluate(&values, &conds).unwrap();
        assert!(!view.placement_enabled());
        assert!(view.placement_section_visible());
        assert_eq!(view.placement_stale_reason(), Some(STALE_PLACEMENTS_REASON));

        // On poo, placements are not applicable at all (hidden, not shown stale).
        values.harness = "poo".into();
        let poo_view = form.evaluate(&values, &conds).unwrap();
        assert!(!poo_view.placement_section_visible());
        assert_eq!(poo_view.placement_stale_reason(), None);
    }

    #[test]
    fn play_recommends_resets_when_switching_to_a_less_capable_host() {
        let form = NewSessionForm::new().unwrap();
        let capable = base_conditions();

        // Multi-agent draft becomes foul when switching to a host without derby.room.
        let multi_values = NewSessionValues {
            agent_count: 2,
            ..base_values()
        };
        let before_multi = form.evaluate(&multi_values, &capable).unwrap();
        let no_rooms = NewSessionConditions {
            rooms_supported: false,
            ..capable.clone()
        };
        let after_multi = form.evaluate(&multi_values, &no_rooms).unwrap();
        assert!(!after_multi.multi_agent_fair());
        let multi_fouls = form.play(&before_multi, &after_multi, &multi_values);
        assert!(
            multi_fouls.iter().any(|f| f.field == "agent_count"),
            "{multi_fouls:?}"
        );

        // Single-agent session: switching to a host lacking agy / xhigh / sandbox flags
        // harness, reasoning, and placement for reset via Umpire play().
        let session_values = NewSessionValues {
            agent_count: 1,
            harness: "agy".into(),
            reasoning: Some("xhigh".into()),
            placement: Some("sandbox".into()),
            ..base_values()
        };
        let mut capable_session = capable.clone();
        capable_session.reasoning_levels =
            vec!["low".into(), "medium".into(), "high".into(), "xhigh".into()];
        let before_session = form.evaluate(&session_values, &capable_session).unwrap();

        let limited_session = NewSessionConditions {
            has_harnesses: true,
            available_harnesses: vec!["poo".into(), "claude".into()],
            reasoning_levels: vec!["low".into(), "medium".into()],
            has_placements: true,
            placement_ids: vec!["plain".into()],
            ..capable
        };
        let after_session = form.evaluate(&session_values, &limited_session).unwrap();
        assert!(!after_session.harness_fair());
        assert!(!after_session.reasoning_fair());
        assert!(!after_session.placement_enabled());
        assert!(!after_session.model_input_enabled());
        assert!(!after_session.agy_usage_visible());
        let session_fouls = form.play(&before_session, &after_session, &session_values);
        for field in ["harness", "reasoning", "placement"] {
            assert!(
                session_fouls.iter().any(|f| f.field == field),
                "expected {field} in {session_fouls:?}"
            );
        }
    }
}
