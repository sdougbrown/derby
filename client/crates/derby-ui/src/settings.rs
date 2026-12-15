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

pub struct Settings {
    pub fields: Vec<FormField>,
    pub effective: Values,
    edits: BTreeMap<Field, TextEdit>,
    open: Option<Field>,
    pub(crate) return_to: String,
}

impl Settings {
    pub fn new(fields: Vec<FormField>, effective: Values) -> Self {
        Self {
            fields,
            effective,
            edits: BTreeMap::new(),
            open: None,
            return_to: crate::menu::TRIGGER.into(),
        }
    }

    pub(crate) fn reset(&mut self) {
        self.open = None;
        self.edits.clear();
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
        self.edits.insert(field, TextEdit::new(value));
    }
}
