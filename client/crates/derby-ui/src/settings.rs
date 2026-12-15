//! Session form projection. Only observed values belong on the composer chips.
mod picker;
pub(crate) use picker::{chips, cycle, popover};
use rune::TextEdit;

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
    #[cfg(not(target_arch = "wasm32"))]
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
            #[cfg(not(target_arch = "wasm32"))]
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
    draft: Option<(Field, String)>,
    picker: Option<Picker>,
}

struct Picker {
    field: Field,
    search: TextEdit,
    active: usize,
}

impl Settings {
    #[cfg(not(target_arch = "wasm32"))]
    pub(crate) fn observe(&mut self, f: crate::live::settings::Form) {
        self.fields = f.fields;
        self.effective = f.effective;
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
            draft: None,
            picker: None,
        }
    }

    fn field(&self, field: Field) -> Option<&FormField> {
        self.fields.iter().find(|f| f.field() == Some(field))
    }

    fn options(&self, field: Field) -> &[String] {
        self.field(field)
            .filter(|f| !f.masked && f.kind == "select")
            .map_or(&[], |f| &f.options)
    }

    fn reason(&self, field: Field) -> Option<&str> {
        if let Some(state) = &self.unavailable {
            return Some(state.reason());
        }
        if let Some(SettingsError::Wire(message)) = &self.error {
            return Some(message);
        }
        match self.field(field) {
            Some(f) => f.reason(),
            None => Some("This setting isn’t available for this session."),
        }
    }

    pub(crate) fn open(&mut self, field: Field, query: &str) {
        if self.reason(field).is_some() {
            return;
        }
        let active = if field == Field::Reasoning {
            self.options(field)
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
            Field::ChatModel => values.chat_model = Some(value.clone()),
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
