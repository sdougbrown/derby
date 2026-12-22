//! Availability and command routing for the pinned Poo intent table.

use crate::{Command, Session, Store, go_quote::quote, live, request};
use derby_wire::{Method, poo};
use serde::{Deserialize, de::DeserializeOwned};
use serde_json::{Map, Value, json};
use umpire::{AvailabilityMap, Umpire, UmpireError};

const TABLE: &[u8] = include_bytes!("../../../../contracts/poo/intents.umpire.json");

pub struct Actions {
    engine: Umpire,
    order: Vec<String>,
}

#[derive(Debug, PartialEq, Eq)]
pub struct Availability<'a> {
    pub intent: &'a str,
    pub enabled: bool,
    pub reason: String,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Refusal {
    Evaluation(UmpireError),
    Disabled { reason: String },
    UnknownIntent,
    IntentUnavailable { reason: String },
    Protected,
    NoCurrentRun,
    InvalidArguments(String),
    Submission(crate::submission::Unavailable),
}

impl Actions {
    pub fn new() -> Result<Self, UmpireError> {
        let schema = umpire::parse_schema(TABLE)?;
        let order = schema.field_order.clone();
        let engine = Umpire::from_schema(schema)?;
        Ok(Self { engine, order })
    }

    /// Evaluate the last applied projection, with any models/list result the caller holds.
    pub fn availability(
        &self,
        store: &Store,
        session_id: &str,
        catalog: Option<&poo::ModelsResult>,
    ) -> Result<Vec<Availability<'_>>, UmpireError> {
        let mut checked = self.check(store.session(session_id), catalog)?;
        self.order
            .iter()
            .map(|intent| {
                let status = checked.swap_remove(intent).ok_or_else(|| UmpireError {
                    message: format!("intent table did not evaluate {intent:?}"),
                })?;
                Ok(Availability {
                    intent,
                    enabled: status.enabled,
                    reason: status.reason,
                })
            })
            .collect()
    }

    /// Check availability before interpreting args or returning a command. Permission
    /// answers are not commands from this router; the review UI uses `Store::answer`.
    /// Input intents return a journal effect; only persistence acknowledgment releases the send.
    pub fn route(
        &self,
        store: &mut Store,
        session_id: &str,
        catalog: Option<&poo::ModelsResult>,
        intent: &str,
        args: &Value,
    ) -> Result<Command, Refusal> {
        let session = store.session(session_id);
        let mut checked = self.check(session, catalog).map_err(Refusal::Evaluation)?;
        let status = checked.swap_remove(intent).ok_or(Refusal::UnknownIntent)?;
        if !status.enabled {
            return Err(Refusal::Disabled {
                reason: status.reason,
            });
        }
        if matches!(intent, "model.select" | "reasoning.set" | "reasoning.cycle")
            && !session.is_some_and(|s| s.caps().configure_model)
        {
            return Err(Refusal::Disabled {
                reason: "this session cannot change its model".into(),
            });
        }

        let command = Self::route_intent(session, session_id, catalog, intent, args)?;
        match command {
            Command::Request {
                method: Method::RunPrompt | Method::RunMessage,
                ..
            } => store.send_input(command).map_err(Refusal::Submission),
            _ => Ok(command),
        }
    }

    fn route_intent(
        session: Option<&Session>,
        session_id: &str,
        catalog: Option<&poo::ModelsResult>,
        intent: &str,
        args: &Value,
    ) -> Result<Command, Refusal> {
        let snapshot = session.and_then(|s| s.live().snapshot());
        let session_id = session_id.to_owned();
        Ok(match intent {
            "prompt.submit" => {
                let args: TextArgs = decode(args)?;
                request(
                    Method::RunPrompt,
                    poo::PromptParams {
                        session_id,
                        text: nonempty_text(intent, args.text)?,
                        attachments: None,
                        delivered: None,
                        submission_id: None,
                    },
                )
            }
            "run.steer" => {
                let args: SteerArgs = decode(args)?;
                request(
                    Method::RunMessage,
                    poo::MessageParams {
                        session_id,
                        text: nonempty_text(intent, args.text)?,
                        mode: Some(args.mode.as_str().into()),
                        attachments: None,
                        delivered: None,
                        submission_id: None,
                    },
                )
            }
            "run.cancel" => {
                decode::<NoArgs>(args)?;
                let run = session
                    .and_then(|s| s.live().confirmed_snapshot())
                    .and_then(live::run)
                    .filter(|run| !run.id.is_empty())
                    .ok_or(Refusal::NoCurrentRun)?;
                request(
                    Method::RunCancel,
                    poo::CancelParams {
                        session_id,
                        run_id: run.id.clone(),
                    },
                )
            }
            "run.background" => {
                let args: BackgroundArgs = decode(args)?;
                let calls = calls(snapshot);
                let handle = if args.handle.is_empty() {
                    // Go orders r<n> by byte length first, then lexicographically.
                    calls
                        .into_iter()
                        .flatten()
                        .filter(|(_, call)| call.eligible)
                        .map(|(handle, _)| handle.as_str())
                        .max_by_key(|handle| (handle.len(), *handle))
                        .unwrap_or_default()
                } else {
                    &args.handle
                };
                if !calls
                    .and_then(|calls| calls.get(handle))
                    .is_some_and(|call| call.eligible)
                {
                    return Err(Refusal::InvalidArguments(format!(
                        "run.background names {}, which is no call of this session's that can move to the background",
                        quote(handle)
                    )));
                }
                request(
                    Method::RunBackground,
                    poo::BackgroundParams {
                        session_id,
                        handle: handle.into(),
                        run_id: snapshot
                            .and_then(live::run)
                            .map(|r| r.id.clone())
                            .unwrap_or_default(),
                    },
                )
            }
            "job.cancel" => {
                let args: JobArgs = decode(args)?;
                if !jobs(snapshot)
                    .and_then(|jobs| jobs.get(&args.job))
                    .is_some_and(job_alive)
                {
                    return Err(Refusal::InvalidArguments(format!(
                        "job.cancel names {}, which is no running job of this session's",
                        quote(&args.job)
                    )));
                }
                request(
                    Method::JobCancel,
                    poo::JobCancelParams {
                        session_id,
                        job: args.job,
                    },
                )
            }
            "model.select" => {
                let model = string_arg(args, Some("model"))?;
                let current = snapshot
                    .and_then(live::model)
                    .map(|m| m.0)
                    .unwrap_or_default();
                if model != current
                    && !catalog_entry(catalog, model)
                        .and_then(|entry| entry.ops.as_ref())
                        .is_some_and(|ops| ops.iter().any(|op| op == "chat"))
                {
                    return Err(Refusal::InvalidArguments(format!(
                        "model.select names {}, which is no chat model of the catalog's",
                        quote(model)
                    )));
                }
                configure(
                    session_id,
                    Some(poo::ModelRoles {
                        chat: (!model.is_empty()).then(|| model.into()),
                        ..Default::default()
                    }),
                    None,
                )
            }
            "reasoning.set" => {
                let level = string_arg(args, Some("level"))?;
                let (_, levels) = reasoning_of(snapshot, catalog);
                if level.is_empty()
                    || (!levels.is_empty() && !levels.iter().any(|name| equal_fold(name, level)))
                {
                    return Err(Refusal::InvalidArguments(format!(
                        "reasoning.set names {}, which is not one of the chat model's levels [{}]",
                        quote(level),
                        levels.join(" ")
                    )));
                }
                configure(session_id, None, Some(level))
            }
            "reasoning.cycle" => {
                string_arg(args, None)?;
                let (mode, levels) = reasoning_of(snapshot, catalog);
                let current = snapshot
                    .and_then(live::model)
                    .and_then(|m| m.1)
                    .unwrap_or_default();
                let level = if levels.is_empty() {
                    if matches!(mode, "budget" | "none") {
                        return Err(Refusal::IntentUnavailable {
                            reason: "the chat model has no levels to climb and no switch to flip"
                                .into(),
                        });
                    }
                    next_level(LEVELS.iter().copied(), current)
                } else {
                    next_level(levels.iter().map(String::as_str), current)
                };
                configure(session_id, None, Some(level))
            }
            "form.open" => {
                let form = string_arg(args, Some("form"))?;
                if form.is_empty() {
                    return Err(Refusal::InvalidArguments(
                        "form.open takes the name of a form".into(),
                    ));
                }
                request(
                    Method::ViewForm,
                    poo::FormParams {
                        session_id,
                        form: form.into(),
                    },
                )
            }
            "ask.allow" | "ask.deny" => return Err(Refusal::Protected),
            _ => return Err(Refusal::UnknownIntent),
        })
    }

    fn check(
        &self,
        session: Option<&Session>,
        catalog: Option<&poo::ModelsResult>,
    ) -> Result<AvailabilityMap, UmpireError> {
        self.engine
            .check(&Map::new(), &conditions(session, catalog), None)
    }
}

fn conditions(
    session: Option<&Session>,
    catalog: Option<&poo::ModelsResult>,
) -> Map<String, Value> {
    let state = session.and_then(|s| s.live().snapshot());
    let run_active = state
        .and_then(live::run)
        .is_some_and(|run| run.phase == "active");
    let admission = match state {
        Some(poo::LiveState::Full(s)) => s.admission.as_str(),
        Some(poo::LiveState::Summary(s)) => s.admission.as_str(),
        Some(poo::LiveState::Minimal(s)) => s.admission.as_str(),
        None => "",
    };
    let caps = session
        .map(Session::caps)
        .unwrap_or_else(crate::native_caps);
    let (mode, levels) = reasoning_of(state, catalog);
    [
        ("prompt_available", json!(admission == "open")),
        ("steer_available", json!(run_active && caps.steer)),
        ("run_active", json!(run_active)),
        (
            "call_backgroundable",
            json!(calls(state).is_some_and(|rows| rows.values().any(|c| c.eligible))),
        ),
        (
            "jobs_running",
            json!(jobs(state).is_some_and(|rows| rows.values().any(job_alive))),
        ),
        (
            "reasoning_settable",
            json!(!mode.is_empty() && mode != "none"),
        ),
        (
            "reasoning_cyclable",
            json!(!levels.is_empty() || mode == "toggle"),
        ),
        ("reasoning_levels", json!(levels)),
        (
            "ask_outstanding",
            json!(session.is_some_and(|s| !s.asks().is_empty())),
        ),
    ]
    .into_iter()
    .map(|(key, value)| (key.into(), value))
    .collect()
}

fn reasoning_of<'a>(
    state: Option<&'a poo::LiveState>,
    catalog: Option<&'a poo::ModelsResult>,
) -> (&'a str, &'a [String]) {
    let (chat, mode, levels) = match state {
        Some(poo::LiveState::Full(s)) => (
            s.model.chat.as_str(),
            s.model.reasoning_mode.as_deref(),
            s.model.reasoning_levels.as_deref(),
        ),
        Some(poo::LiveState::Summary(s)) => (
            s.model.chat.as_str(),
            s.model.reasoning_mode.as_deref(),
            None,
        ),
        _ => ("", None, None),
    };
    let (mode, levels) = match catalog_entry(catalog, chat) {
        Some(entry) => (
            entry.reasoning_mode.as_deref(),
            entry.reasoning_levels.as_deref(),
        ),
        None => (mode, levels),
    };
    (mode.unwrap_or_default(), levels.unwrap_or_default())
}

fn catalog_entry<'a>(
    catalog: Option<&'a poo::ModelsResult>,
    model: &str,
) -> Option<&'a poo::ModelInfo> {
    catalog?
        .models
        .as_ref()?
        .iter()
        .rfind(|entry| entry.name == model)
}

const LEVELS: &[&str] = &[
    "default", "minimal", "low", "medium", "high", "xhigh", "max", "off",
];

fn equal_fold(a: &str, b: &str) -> bool {
    use regex_syntax::hir::{ClassUnicode, ClassUnicodeRange};
    if a.is_ascii() && b.is_ascii() {
        return a.eq_ignore_ascii_case(b);
    }
    let (mut a, mut b) = (a.chars(), b.chars());
    loop {
        match (a.next(), b.next()) {
            (Some(a), Some(b)) if a == b => continue,
            (Some(a), Some(b)) => {
                let mut class = ClassUnicode::new([ClassUnicodeRange::new(a, a)]);
                class.case_fold_simple();
                if !class
                    .iter()
                    .any(|range| (range.start()..=range.end()).contains(&b))
                {
                    return false;
                }
            }
            (None, None) => return true,
            _ => return false,
        }
    }
}

fn next_level<'a>(mut levels: impl Iterator<Item = &'a str>, current: &str) -> &'a str {
    let first = levels.next().expect("nonempty reasoning levels");
    if !equal_fold(first, current) && !levels.by_ref().any(|level| equal_fold(level, current)) {
        return first;
    }
    levels.next().unwrap_or(first)
}

fn configure(session_id: String, models: Option<poo::ModelRoles>, level: Option<&str>) -> Command {
    request(
        Method::SessionConfigure,
        poo::ConfigureParams {
            session_id,
            models,
            reasoning: level.map(str::to_owned),
            prompt_overrides: None,
        },
    )
}

// The settings routes take either an empty object or one string field. Match
// DecodeParams's strict refusals as well as its defaults for omitted fields.
fn string_arg<'a>(args: &'a Value, field: Option<&str>) -> Result<&'a str, Refusal> {
    let bad = |message| Err(Refusal::InvalidArguments(message));
    let kind = |v: &Value| match v {
        Value::Null => "null",
        Value::Bool(_) => "bool",
        Value::Number(_) => "number",
        Value::Array(_) => "array",
        Value::Object(_) => "object",
        Value::String(_) => "string",
    };
    let Some(object) = args.as_object() else {
        return bad(if args.is_null() {
            "the params are null".into()
        } else {
            format!(
                "json: cannot unmarshal {} into Go value of type struct {{ {} }}",
                kind(args),
                match field {
                    Some("model") => r#"Model string `json:"model"`"#,
                    Some("level") => r#"Level string `json:"level"`"#,
                    Some("form") => r#"Form string `json:"form"`"#,
                    _ => "",
                }
            )
            .replace("{  }", "{}")
        });
    };
    let mut arg = "";
    for (name, value) in object {
        if Some(name.as_str()) != field {
            return bad(format!("json: unknown field {}", quote(name)));
        }
        if value.is_null() {
            return bad(format!("the field {} is null", quote(name)));
        }
        let Some(text) = value.as_str() else {
            return bad(format!(
                "json: cannot unmarshal {} into Go struct field .{name} of type string",
                kind(value)
            ));
        };
        arg = text;
    }
    Ok(arg)
}

fn calls(
    state: Option<&poo::LiveState>,
) -> Option<&std::collections::HashMap<String, poo::LiveCall>> {
    match state? {
        poo::LiveState::Full(s) => s.calls.as_ref(),
        _ => None,
    }
}

fn jobs(
    state: Option<&poo::LiveState>,
) -> Option<&std::collections::HashMap<String, poo::LiveJob>> {
    match state? {
        poo::LiveState::Full(s) => s.jobs.as_ref(),
        _ => None,
    }
}

fn job_alive(job: &poo::LiveJob) -> bool {
    matches!(job.status.as_str(), "running" | "restarting" | "suspended")
}

fn decode<T: DeserializeOwned>(args: &Value) -> Result<T, Refusal> {
    if !args.is_object() {
        return Err(Refusal::InvalidArguments(
            "intent args must be an object".into(),
        ));
    }
    T::deserialize(args).map_err(|err| Refusal::InvalidArguments(err.to_string()))
}

fn nonempty_text(intent: &str, text: String) -> Result<String, Refusal> {
    if text.trim().is_empty() {
        return Err(Refusal::InvalidArguments(format!(
            "{intent} takes a text that is not empty"
        )));
    }
    Ok(text)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct NoArgs {}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct TextArgs {
    #[serde(default)]
    text: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct SteerArgs {
    #[serde(default)]
    text: String,
    #[serde(default)]
    mode: MessageMode,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "snake_case")]
enum MessageMode {
    #[default]
    Steer,
    Interrupt,
    FollowUp,
}

impl MessageMode {
    fn as_str(&self) -> &'static str {
        match self {
            Self::Steer => "steer",
            Self::Interrupt => "interrupt",
            Self::FollowUp => "follow_up",
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct BackgroundArgs {
    #[serde(default)]
    handle: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct JobArgs {
    #[serde(default)]
    job: String,
}

#[cfg(test)]
mod tests;
