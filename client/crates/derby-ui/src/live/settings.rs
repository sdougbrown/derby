use super::*;
use crate::settings::{Field, FormField, Request, SettingsError, Unavailable, Values};
use derby_state::{actions::Actions, settings as core};

#[derive(Default)]
pub(crate) struct Form {
    pub fields: Vec<FormField>,
    pub effective: Values,
    pub reasoning_levels: std::collections::BTreeMap<String, Vec<String>>,
    pub reasoning_settable: std::collections::BTreeMap<String, bool>,
    pub unavailable: Option<Unavailable>,
    pub error: Option<SettingsError>,
}
fn unavailable(reason: core::Unavailable) -> Unavailable {
    use core::Unavailable as U;
    match reason {
        U::Disconnected => Unavailable::Disconnected,
        U::ViewNotNegotiated => Unavailable::ViewNotNegotiated,
        U::NoSelection => Unavailable::NoSelection,
        U::ViewPending => Unavailable::ViewPending,
        U::FormPending => Unavailable::FormPending,
        U::SubmitPending => Unavailable::SubmitPending,
        U::Uncertain(u) => Unavailable::Reconciling(u),
        U::NoDraft => Unavailable::NoDraft,
        U::ForkUnverified => Unavailable::ForkUnverified,
    }
}
pub(super) fn project(store: &Store, id: &str, actions: &Actions) -> Form {
    let mut form = Form::default();
    let Some(s) = store.session(id) else {
        return form;
    };
    let settings = s.settings();
    if let Some(v) = settings.effective() {
        form.effective = Values {
            chat_model: v.chat_model.clone(),
            reasoning: v.reasoning.clone(),
        };
    }
    form.unavailable = if s.closed() {
        None
    } else if let Some(u) = settings.uncertain() {
        Some(Unavailable::Reconciling(u))
    } else if let Err(reason) = store.view() {
        Some(unavailable(reason))
    } else if settings.snapshot().is_none() {
        Some(Unavailable::FormPending)
    } else if matches!(
        store.submit_settings(),
        Err(core::Unavailable::SubmitPending)
    ) {
        Some(Unavailable::SubmitPending)
    } else {
        None
    };
    let blocked = actions
        .availability(store, id, None)
        .ok()
        .into_iter()
        .flatten()
        .find(|a| a.intent == "model.select" && !a.enabled)
        .map(|_| "Available between runs.".to_string());
    if let Some(snapshot) = settings.snapshot() {
        if let Some(fields) = snapshot.fields.as_ref() {
            form.fields = fields
                .iter()
                .map(|f| FormField {
                    name: f.name.clone(),
                    kind: f.kind.clone(),
                    label: f.label.clone(),
                    options: f.options.clone().unwrap_or_default(),
                    masked: f.masked.unwrap_or(false),
                    unavailable: blocked.clone(),
                })
                .collect();
        }
        if let Some(derived) = snapshot.derived.as_ref() {
            for (name, condition) in derived {
                let Some(table) = &condition.table else {
                    continue;
                };
                if condition.from != "models.chat" {
                    continue;
                }
                match name.as_str() {
                    "reasoning_levels" => {
                        for (model, value) in table {
                            let Some(items) = value.as_array() else {
                                continue;
                            };
                            form.reasoning_levels.insert(
                                model.clone(),
                                items
                                    .iter()
                                    .filter_map(serde_json::Value::as_str)
                                    .map(str::to_owned)
                                    .collect(),
                            );
                        }
                    }
                    "reasoning_settable" => {
                        for (model, value) in table {
                            if let Some(enabled) = value.as_bool() {
                                form.reasoning_settable.insert(model.clone(), enabled);
                            }
                        }
                    }
                    _ => {}
                }
            }
        }
    }
    use core::SettingsError as E;
    form.error = settings.error().map(|e| match e {
        E::Field { field, message } => SettingsError::Field {
            field: match field {
                core::Field::ChatModel => Field::ChatModel,
                core::Field::Reasoning => Field::Reasoning,
            },
            message: message.clone(),
        },
        E::InvalidForm { message } => SettingsError::InvalidForm {
            message: message.clone(),
        },
        E::RequiresFork { reason, message } => SettingsError::RequiresFork {
            reason: unavailable(reason.clone()),
            message: message.clone(),
        },
        E::Wire(_) => SettingsError::Wire("Could not update session settings.".into()),
    });
    if store.view_fault().is_some() {
        form.error = Some(SettingsError::Wire("Cannot open session settings.".into()))
    }
    form
}
pub(super) fn submit<L: Link>(driver: &mut Core<L>, req: Request) -> bool {
    driver.dispatch(|s, _| {
        let command = match req {
            Request::FormSubmit {
                session_id, values, ..
            } if s.selected_session() == Some(&session_id) => s
                .edit_settings(core::Values {
                    chat_model: values.chat_model,
                    reasoning: values.reasoning,
                })
                .and_then(|_| s.submit_settings())
                .ok(),
            Request::Form { session_id, .. } if s.selected_session() == Some(&session_id) => {
                if s.view_fault().is_some() {
                    return (true, s.retry_view());
                }
                s.read_settings().ok()
            }
            _ => None,
        };
        (command.is_some(), command.into_iter().collect())
    }) == Ok(true)
}
