//! Session form projection. Edits belong to the sheet, never to the observed values.
mod sheet;
use rune::TextEdit;
pub(crate) use sheet::sheet;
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
        if self.field().is_none() {
            return Some("This setting isn’t supported yet.");
        }
        match self.kind.as_str() {
            "select" if self.options.is_empty() => Some("No choices available."),
            "select" | "text" => None,
            _ => Some("This type of control isn’t supported yet."),
        }
    }

    fn display(&self, value: Option<&str>) -> String {
        if self.masked {
            return "••••••".into();
        }
        match value {
            None => "Not set".into(),
            Some(v) if self.kind != "select" => v.into(),
            Some("deepseek-v4.1-flash") => "DeepSeek V4.1 Flash".into(),
            Some(v) => {
                let mut label = v.replace(['_', '-'], " ");
                if let Some(first) = label.get_mut(..1) {
                    first.make_ascii_uppercase();
                }
                label
            }
        }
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
            Self::SubmitPending => "Applying changes…",
            Self::Uncertain(_) => "Outcome unknown — checking status",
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
    saved: bool,
    edits: BTreeMap<Field, TextEdit>,
    open: Option<Field>,
    pub(crate) return_to: String,
}

impl Settings {
    pub fn new(fields: Vec<FormField>, effective: Values) -> Self {
        Self {
            fields,
            effective,
            unavailable: None,
            error: None,
            requests: vec![],
            saved: false,
            edits: BTreeMap::new(),
            open: None,
            return_to: crate::menu::TRIGGER.into(),
        }
    }

    pub(crate) fn reset(&mut self) {
        self.open = None;
        self.edits.clear();
        self.changed();
    }

    fn value(&self, field: Field) -> Option<&str> {
        self.edits
            .get(&field)
            .map(|e| e.text.as_str())
            .or_else(|| self.effective.get(field))
    }

    pub fn draft(&self) -> Option<Values> {
        let draft = Values {
            chat_model: self.value(Field::ChatModel).map(String::from),
            reasoning: self.value(Field::Reasoning).map(String::from),
        };
        (draft != self.effective).then_some(draft)
    }

    pub fn edit(&mut self, field: Field, value: &str) {
        self.open = None;
        if self.locked() || self.value(field) == Some(value) {
            return;
        }
        self.edits.insert(field, TextEdit::new(value));
        self.changed();
    }

    fn changed(&mut self) {
        self.saved = false;
        if !matches!(self.error, Some(SettingsError::Wire(_))) {
            self.error = None;
        }
    }

    fn locked(&self) -> bool {
        matches!(
            self.unavailable,
            Some(Unavailable::SubmitPending | Unavailable::Uncertain(_) | Unavailable::FormPending)
        )
    }

    // A rejection can quote the submitted value, even in form-level prose.
    fn message<'a>(&self, message: &'a str) -> &'a str {
        for f in self.fields.iter().filter(|f| f.masked) {
            if let Some(field) = f.field()
                && [self.value(field), self.effective.get(field)]
                    .into_iter()
                    .flatten()
                    .any(|v| !v.is_empty() && message.contains(v))
            {
                return "Check the masked setting.";
            }
        }
        message
    }

    fn reason(&self) -> Option<&str> {
        if let Some(state) = &self.unavailable {
            return Some(state.reason());
        }
        match &self.error {
            Some(SettingsError::Field { .. }) => return Some("Check the highlighted setting."),
            Some(SettingsError::InvalidForm { message }) => return Some(message),
            Some(SettingsError::RequiresFork { reason, .. }) => return Some(reason.reason()),
            Some(SettingsError::Wire(message)) => return Some(message),
            None => {}
        }
        if self.draft().is_none() {
            return Some(if self.saved {
                "Saved"
            } else {
                Unavailable::NoDraft.reason()
            });
        }
        for f in &self.fields {
            if let Some(field) = f.field()
                && self.value(field) != self.effective.get(field)
            {
                if let Some(reason) = f.reason() {
                    return Some(reason);
                }
                if f.kind == "select"
                    && !f
                        .options
                        .iter()
                        .any(|v| Some(v.as_str()) == self.value(field))
                {
                    return Some("Choose an available option.");
                }
            }
        }
        None
    }

    fn apply(&mut self, session_id: String) {
        if self.reason().is_none()
            && let Some(values) = self.draft()
        {
            self.requests.push(Request::FormSubmit {
                session_id,
                form: "session",
                values,
            });
            self.unavailable = Some(Unavailable::SubmitPending);
        }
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
                self.reset();
                self.saved = true;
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
            self.unavailable = None;
            self.error = None;
        }
    }
}
