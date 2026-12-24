//! Session form projection. Only observed values belong on the composer chips.
mod picker;
pub(crate) use picker::{chips, cycle, notice, popover, rank};
use rune::TextEdit;
use std::collections::BTreeMap;

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Field {
    ChatModel,
    Reasoning,
}

#[derive(Clone, PartialEq, Eq, Default)]
pub struct Values {
    pub chat_model: Option<String>,
    pub reasoning: Option<String>,
}

impl Values {
    fn get(&self, field: Field) -> Option<&str> {
        match field {
            Field::ChatModel => self.chat_model.as_deref(),
            Field::Reasoning => self.reasoning.as_deref(),
        }
    }
}

pub struct FormField {
    pub name: String,
    pub kind: String,
    pub label: String,
    pub options: Vec<String>,
    pub masked: bool,
    pub unavailable: Option<String>,
}

impl FormField {
    pub fn select(name: &str, label: &str, options: &[&str]) -> Self {
        Self {
            name: name.into(),
            kind: "select".into(),
            label: label.into(),
            options: options.iter().map(|v| v.to_string()).collect(),
            masked: false,
            unavailable: None,
        }
    }

    fn field(&self) -> Option<Field> {
        match self.name.as_str() {
            "models.chat" => Some(Field::ChatModel),
            "reasoning" => Some(Field::Reasoning),
            _ => None,
        }
    }

    fn reason(&self) -> Option<&str> {
        if let Some(reason) = &self.unavailable {
            return Some(reason);
        }
        if self.masked || self.kind != "select" {
            return Some("This setting can’t be picked here.");
        }
        self.options.is_empty().then_some(match self.field() {
            Some(Field::Reasoning) => "No reasoning levels available.",
            _ => "No chat models available.",
        })
    }
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub struct UncertainSubmit {
    pub connection: u64,
    pub request: u64,
}

pub enum Unavailable {
    Disconnected,
    ViewNotNegotiated,
    NoSelection,
    ViewPending,
    FormPending,
    SubmitPending,
    Uncertain(UncertainSubmit),
    Reconciling(derby_state::settings::UncertainSubmit),
    NoDraft,
    ForkUnverified,
    Table(String),
}

impl Unavailable {
    fn reason(&self) -> &str {
        match self {
            Self::Disconnected => "Disconnected. Reconnect to apply changes.",
            Self::ViewNotNegotiated => "The server hasn’t enabled session settings.",
            Self::NoSelection => "Select a session first.",
            Self::ViewPending => "Opening the session…",
            Self::FormPending => "Loading settings…",
            Self::SubmitPending => "Applying…",
            Self::Uncertain(_) => "Outcome unknown — checking status",
            Self::Reconciling(_) => "Outcome unknown — checking status",
            Self::NoDraft => "No changes",
            Self::ForkUnverified => "Fork unavailable: the session store hasn’t been verified.",
            Self::Table(reason) => reason,
        }
    }
}

pub enum SettingsError {
    Field {
        field: Field,
        message: String,
    },
    InvalidForm {
        message: String,
    },
    RequiresFork {
        reason: Unavailable,
        message: String,
    },
    Wire(String),
}

pub enum Request {
    FormSubmit {
        session_id: String,
        form: &'static str,
        values: Values,
    },
    Form {
        session_id: String,
        form: &'static str,
    },
}

pub struct Settings {
    pub fields: Vec<FormField>,
    pub effective: Values,
    pub unavailable: Option<Unavailable>,
    pub error: Option<SettingsError>,
    pub requests: Vec<Request>,
    reasoning_levels: BTreeMap<String, Vec<String>>,
    reasoning_settable: BTreeMap<String, bool>,
    draft: Option<(Field, String)>,
    picker: Option<Picker>,
}

struct Picker {
    field: Field,
    search: TextEdit,
    active: usize,
}

impl Settings {
    pub(crate) fn observe(&mut self, f: crate::live::settings::Form) {
        self.fields = f.fields;
        self.effective = f.effective;
        self.reasoning_levels = f.reasoning_levels;
        self.reasoning_settable = f.reasoning_settable;
        if f.error.is_none()
            && f.unavailable.is_none()
            && (self.draft().as_ref() == Some(&self.effective)
                || matches!(self.unavailable, Some(Unavailable::SubmitPending)))
        {
            self.draft = None;
            self.picker = None;
        }
        self.error = f.error;
        self.unavailable = f.unavailable;
    }
    pub fn new(fields: Vec<FormField>, effective: Values) -> Self {
        Self {
            fields,
            effective,
            unavailable: None,
            error: None,
            requests: vec![],
            reasoning_levels: BTreeMap::new(),
            reasoning_settable: BTreeMap::new(),
            draft: None,
            picker: None,
        }
    }

    fn field(&self, field: Field) -> Option<&FormField> {
        self.fields.iter().find(|f| f.field() == Some(field))
    }

    fn model(&self) -> Option<&str> {
        if let Some((Field::ChatModel, value)) = &self.draft {
            Some(value)
        } else {
            self.effective.chat_model.as_deref()
        }
    }

    pub(crate) fn options(&self, field: Field) -> Vec<String> {
        match field {
            Field::Reasoning => {
                if let Some(model) = self.model() {
                    if self.reasoning_settable.get(model) == Some(&false) {
                        return vec![];
                    }
                    if let Some(levels) = self.reasoning_levels.get(model) {
                        return levels.clone();
                    }
                }
                self.field(field)
                    .filter(|f| !f.masked && f.kind == "select")
                    .map_or_else(Vec::new, |f| f.options.clone())
            }
            Field::ChatModel => self
                .field(field)
                .filter(|f| !f.masked && f.kind == "select")
                .map_or_else(Vec::new, |f| f.options.clone()),
        }
    }

    fn reason(&self, field: Field) -> Option<&str> {
        if let Some(state) = &self.unavailable {
            return Some(state.reason());
        }
        if let Some(SettingsError::Wire(message)) = &self.error {
            return Some(message);
        }
        if field == Field::Reasoning
            && let Some(model) = self.model()
        {
            if self.reasoning_settable.get(model) == Some(&false) {
                return Some("This model controls its reasoning automatically.");
            }
            if self
                .reasoning_levels
                .get(model)
                .is_some_and(|levels| levels.is_empty())
            {
                return Some("This model has no reasoning levels.");
            }
        }
        match self.field(field) {
            Some(f) if f.reason().is_none() => None,
            Some(f) => f.reason(),
            None => Some("This setting isn’t available for this session."),
        }
    }

    pub(crate) fn picker_open(&self) -> bool {
        self.picker.is_some()
    }

    pub(crate) fn open(&mut self, field: Field, query: &str) {
        if self.reason(field).is_some() {
            return;
        }
        let active = if field == Field::Reasoning {
            let options = self.options(field);
            options
                .iter()
                .position(|v| Some(v.as_str()) == self.effective.get(field))
                .unwrap_or_default()
        } else {
            0
        };
        self.picker = Some(Picker {
            field,
            search: TextEdit::new(query),
            active,
        });
    }

    pub fn draft(&self) -> Option<Values> {
        let (field, value) = self.draft.as_ref()?;
        let mut values = self.effective.clone();
        match field {
            Field::ChatModel => {
                values.chat_model = Some(value.clone());
                if let Some(levels) = self.reasoning_levels.get(value)
                    && values.reasoning.as_ref().is_some_and(|reasoning| {
                        !levels
                            .iter()
                            .any(|level| level.eq_ignore_ascii_case(reasoning))
                    })
                {
                    values.reasoning = None;
                }
            }
            Field::Reasoning => values.reasoning = Some(value.clone()),
        }
        Some(values)
    }

    pub(crate) fn choose(&mut self, session_id: String, field: Field, value: &str) {
        if self.reason(field).is_some() || !self.options(field).iter().any(|v| v == value) {
            return;
        }
        if self.effective.get(field) == Some(value) {
            self.picker = None;
            return;
        }
        self.error = None;
        self.draft = Some((field, value.into()));
        self.requests.push(Request::FormSubmit {
            session_id,
            form: "session",
            values: self.draft().unwrap(),
        });
        self.unavailable = Some(Unavailable::SubmitPending);
    }

    /// The successful value comes from the model observation, not the submit echo.
    pub fn submitted(&mut self, outcome: Result<Values, SettingsError>) {
        if !matches!(self.unavailable, Some(Unavailable::SubmitPending)) {
            return;
        }
        self.unavailable = None;
        match outcome {
            Ok(observed) => {
                self.effective = observed;
                self.picker = None;
                self.draft = None;
                self.error = None;
            }
            Err(error) => self.error = Some(error),
        }
    }

    fn retry(&mut self, session_id: String) {
        if !matches!(self.error, Some(SettingsError::Wire(_))) {
            return;
        }
        self.error = None;
        if !matches!(self.unavailable, Some(Unavailable::Uncertain(_))) {
            self.unavailable = Some(Unavailable::FormPending);
        }
        self.requests.push(Request::Form {
            session_id,
            form: "session",
        });
    }

    pub fn read(&mut self, form: &str, reconcile: Option<UncertainSubmit>, observed: Values) {
        let matches = match self.unavailable {
            Some(Unavailable::Uncertain(id)) => Some(id) == reconcile,
            Some(Unavailable::FormPending) => reconcile.is_none(),
            _ => false,
        };
        if matches && form == "session" {
            self.effective = observed;
            if self.draft().as_ref() == Some(&self.effective) {
                self.draft = None;
                self.picker = None;
            }
            self.unavailable = None;
            self.error = None;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reasoning_options_follow_the_current_model_and_default_is_none() {
        let fields = vec![
            FormField::select("models.chat", "Chat model", &["fast", "deep", "plain"]),
            FormField::select(
                "reasoning",
                "Reasoning",
                &["minimal", "low", "high", "maximal"],
            ),
        ];
        let mut form = crate::live::settings::Form {
            fields,
            effective: Values {
                chat_model: Some("fast".into()),
                reasoning: None,
            },
            ..Default::default()
        };
        form.reasoning_levels
            .insert("fast".into(), vec!["low".into(), "high".into()]);
        form.reasoning_levels
            .insert("deep".into(), vec!["minimal".into(), "maximal".into()]);
        form.reasoning_settable.insert("plain".into(), false);
        let mut settings = Settings::new(vec![], Values::default());
        settings.observe(form);
        assert_eq!(settings.options(Field::Reasoning), ["low", "high"]);
        assert_eq!(settings.reason(Field::Reasoning), None);
        settings.effective.reasoning = Some("high".into());
        settings.choose("s".into(), Field::ChatModel, "deep");
        let draft = settings.draft().unwrap();
        assert_eq!(draft.chat_model.as_deref(), Some("deep"));
        assert_eq!(draft.reasoning, None);
        assert_eq!(settings.options(Field::Reasoning), ["minimal", "maximal"]);
        let applied = settings.draft().unwrap();
        settings.submitted(Ok(applied));
        settings.choose("s".into(), Field::ChatModel, "plain");
        assert!(settings.options(Field::Reasoning).is_empty());
        settings.unavailable = None;
        assert!(
            settings
                .reason(Field::Reasoning)
                .is_some_and(|reason| reason.contains("controls its reasoning"))
        );
    }
}
