//! Selected-session view and session form. Terminal presentation is not projected.

use crate::{
    CallResult, Command, Commands, Connection, Fault, Method, Reply, ReplyError, RequestId, Store,
    Target, fault, go_quote::is_quoted, live, poo, pull_pending, request, server_code,
};
use serde_json::{Value, json};

const FORM: &str = "session";

#[derive(Clone, Debug, PartialEq, Eq)]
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
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct UncertainSubmit {
    pub connection: Connection,
    pub request: RequestId,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Field {
    ChatModel,
    Reasoning,
}

#[derive(Debug, PartialEq, Eq)]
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
    Wire(Fault),
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Values {
    pub chat_model: Option<String>,
    pub reasoning: Option<String>,
}

#[derive(Debug, Default)]
pub struct Settings {
    snapshot: Option<poo::FormSnapshot>,
    draft: Option<Values>,
    effective: Option<Values>,
    rev: Option<i64>,
    uncertain: Option<UncertainSubmit>,
    error: Option<SettingsError>,
    refresh_live: bool,
}

impl Settings {
    /// The form schema, choices, and values as of the most recent form read.
    pub fn snapshot(&self) -> Option<&poo::FormSnapshot> {
        self.snapshot.as_ref()
    }
    pub fn draft(&self) -> Option<&Values> {
        self.draft.as_ref()
    }
    /// The latest settings observed from the server, never an optimistic draft.
    pub fn effective(&self) -> Option<&Values> {
        self.effective.as_ref()
    }
    pub fn uncertain(&self) -> Option<UncertainSubmit> {
        self.uncertain
    }
    pub fn error(&self) -> Option<&SettingsError> {
        self.error.as_ref()
    }

    fn observe(&mut self, rev: i64, chat_model: Option<&str>, reasoning: Option<&str>) {
        if Some(rev) > self.rev {
            self.rev = Some(rev);
            self.effective = Some(Values {
                chat_model: chat_model.map(str::to_owned),
                reasoning: reasoning.map(str::to_owned),
            });
        }
    }

    pub(crate) fn observe_live(&mut self, state: &poo::LiveState) {
        if let Some((chat, level)) = live::model(state) {
            self.observe(live::rev(state), Some(chat), level);
        }
    }

    fn observe_view(&mut self, id: &str, view: &View) {
        if let Some(state) = &view.state
            && state["session"]["id"].as_str() == Some(id)
            && let (Some(rev), Some(chat)) =
                (state["rev"].as_i64(), state["model"]["chat"].as_str())
        {
            self.observe(rev, Some(chat), state["model"]["reasoning"].as_str());
        }
    }

    pub(crate) fn retire(&mut self) {
        self.snapshot = None;
        self.effective = None;
        self.rev = None;
        self.refresh_live = false;
    }

    pub(crate) fn lose_submit(&mut self, connection: Connection, request: RequestId) {
        self.uncertain = Some(UncertainSubmit {
            connection,
            request,
        });
    }
}

#[derive(Debug)]
pub struct View {
    pub generation: i64,
    pub rev: i64,
    pub state: Option<Value>,
}

impl View {
    fn apply(&mut self, update: poo::ViewUpdate) -> bool {
        if update.view < self.generation
            || (update.view == self.generation && update.rev <= self.rev)
        {
            return false;
        }
        let replaces_state = update.full || update.state.is_some();
        if replaces_state || update.view != self.generation {
            self.state = update.state;
        }
        self.generation = update.view;
        self.rev = update.rev;
        replaces_state
    }
}

#[derive(Debug)]
pub(crate) struct OwnedView {
    session: String,
    attachment: Option<RequestId>,
    retiring: bool,
    opened_by: Option<RequestId>,
    snapshot: Option<View>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct FormScope {
    opened_by: RequestId,
    generation: i64,
}

#[derive(Debug)]
pub(crate) enum ViewOperation {
    Open(Option<View>, bool),
    Close,
    Form {
        scope: FormScope,
        reconcile: Option<UncertainSubmit>,
        model_rev: Option<i64>,
        superseded: bool,
    },
    Submit(FormScope),
    Configure,
}

impl Store {
    /// Build the initialize request without binding the state store to a transport.
    pub fn initialize(client_name: String, client_version: String) -> Command {
        request(
            Method::Initialize,
            poo::InitializeParams {
                client: poo::Client {
                    name: client_name,
                    version: client_version,
                    capabilities: Some(poo::ClientCapabilities {
                        live_state: Some(true),
                        permission_answers: Some(true),
                        view: Some(poo::ViewCapability {
                            version: 1,
                            slots: None,
                        }),
                    }),
                },
                protocol_versions: Some(vec![1]),
            },
        )
    }

    pub fn selected_session(&self) -> Option<&str> {
        self.selected.as_deref()
    }

    pub fn select_session(&mut self, session: Option<&str>) -> Commands {
        if self.selected.as_deref() != session {
            if let Some(s) = self
                .selected
                .as_ref()
                .and_then(|id| self.sessions.get_mut(id))
            {
                s.tail = Default::default();
            }
            if let Some(view) = self.view.as_mut() {
                view.retiring = true;
                self.sessions
                    .get_mut(&view.session)
                    .unwrap()
                    .settings
                    .snapshot = None;
            }
            self.selected = session.map(str::to_owned);
            if let Some(s) = session.and_then(|id| self.sessions.get_mut(id)) {
                s.tail.wake();
            }
            self.view_fault = None;
        }
        self.drive_view().into_iter().collect()
    }

    pub fn view(&self) -> Result<&View, Unavailable> {
        let id = self.view_session()?;
        self.view
            .as_ref()
            .filter(|view| view.session == id && !view.retiring)
            .and_then(|view| view.snapshot.as_ref())
            .ok_or(Unavailable::ViewPending)
    }

    pub fn view_fault(&self) -> Option<&Fault> {
        self.view_fault.as_ref()
    }

    pub fn retry_view(&mut self) -> Commands {
        self.view_fault = None;
        self.drive_view().into_iter().collect()
    }

    pub fn read_settings(&self) -> Result<Command, Unavailable> {
        let id = self.view_session()?;
        let scope = self.form_scope(id).ok_or(Unavailable::ViewPending)?;
        if self.view_pending(id, Method::ViewForm) {
            return Err(Unavailable::FormPending);
        }
        if self.operations.values().any(|op| {
            matches!(op.kind, crate::OperationKind::View(ViewOperation::Submit(owner)) if owner == scope)
                && op.targets(id)
        }) {
            return Err(Unavailable::SubmitPending);
        }
        Ok(form_request(id))
    }

    /// Request a fresh form read even when an older one is in flight. The older
    /// request is forgotten so its late reply cannot overwrite the fresh fields.
    pub fn refresh_settings(&mut self) -> Commands {
        let Ok(id) = self.view_session().map(str::to_owned) else {
            return vec![];
        };
        if self.form_scope(&id).is_none() {
            return vec![];
        }
        self.operations
            .retain(|_, op| !(op.method == Method::ViewForm && op.targets(&id)));
        vec![form_request(&id)]
    }

    pub fn edit_settings(&mut self, draft: Values) -> Result<(), Unavailable> {
        let id = self.view_session()?;
        self.view()?;
        if self.view_pending(id, Method::ViewFormSubmit) {
            return Err(Unavailable::SubmitPending);
        }
        let id = self.selected.as_deref().unwrap();
        let settings = &mut self.sessions.get_mut(id).unwrap().settings;
        settings.draft = Some(draft);
        settings.error = None;
        Ok(())
    }

    pub fn submit_settings(&self) -> Result<Command, Unavailable> {
        let id = self.view_session()?;
        self.view()?;
        let settings = &self.sessions[id].settings;
        if let Some(uncertain) = settings.uncertain {
            return Err(Unavailable::Uncertain(uncertain));
        }
        if self.view_pending(id, Method::ViewFormSubmit) {
            return Err(Unavailable::SubmitPending);
        }
        if settings.snapshot.is_none() || self.view_pending(id, Method::ViewForm) {
            return Err(Unavailable::FormPending);
        }
        let draft = settings.draft.as_ref().ok_or(Unavailable::NoDraft)?;
        let values = [
            ("models.chat", draft.chat_model.as_ref()),
            ("reasoning", draft.reasoning.as_ref()),
        ]
        .into_iter()
        .filter_map(|(field, value)| Some((field.into(), json!(value?))))
        .collect();
        Ok(request(
            Method::ViewFormSubmit,
            poo::FormSubmitParams {
                session_id: id.into(),
                form: FORM.into(),
                values: Some(values),
            },
        ))
    }

    pub fn fork(&self, _session: &str) -> Result<Command, Unavailable> {
        Err(Unavailable::ForkUnverified)
    }

    fn view_session(&self) -> Result<&str, Unavailable> {
        let caps = self
            .capabilities
            .as_ref()
            .ok_or(Unavailable::Disconnected)?;
        if !caps.view.is_some_and(|view| view.version == 1) {
            return Err(Unavailable::ViewNotNegotiated);
        }
        self.selected.as_deref().ok_or(Unavailable::NoSelection)
    }

    fn view_pending(&self, id: &str, method: Method) -> bool {
        self.operations
            .values()
            .any(|op| op.method == method && op.targets(id))
    }

    fn form_scope(&self, id: &str) -> Option<FormScope> {
        if self.view_session().ok()? != id {
            return None;
        }
        Some(FormScope {
            opened_by: self.view.as_ref()?.opened_by?,
            generation: self.view().ok()?.generation,
        })
    }

    fn read_settings_for(&self, id: &str) -> Commands {
        if self.view_session().ok() != Some(id) {
            return vec![];
        }
        self.read_settings().ok().into_iter().collect()
    }

    pub(crate) fn drive_view(&mut self) -> Option<Command> {
        // Detach already retires the host projection (Poo v0.27.0 wire/methods.go:626–630).
        if let Some(view) = &self.view
            && let Some(session) = self.sessions.get_mut(&view.session)
            && view.attachment != session.confirmed_by
        {
            session.settings.snapshot = None;
            self.view = None;
            self.view_fault = None;
        }
        if self.view_fault.is_some() {
            return None;
        }
        if let Some(view) = &self.view {
            let id = &view.session;
            if !view.retiring
                && self.sessions.get(id).is_some_and(|s| {
                    !matches!(s.phase, crate::Phase::Closed | crate::Phase::Locked)
                })
            {
                return None;
            }
            if self.operations.values().any(|op| {
                matches!(op.method, Method::ViewOpen | Method::ViewClose)
                    && op.target.as_ref().is_some_and(|target| {
                        target.session == *id && target.confirmed.by == view.attachment
                    })
            }) {
                return None;
            }
            return Some(close_request(id));
        }
        let id = self.view_session().ok()?;
        if !self.sessions.get(id).is_some_and(|s| s.subscribed()) {
            return None;
        }
        let session_id = id.to_owned();
        self.view = Some(OwnedView {
            attachment: self.sessions[id].confirmed_by,
            session: session_id.clone(),
            retiring: false,
            opened_by: None,
            snapshot: None,
        });
        // Headless: dimensions are required by v1; they are not UI preferences.
        Some(request(
            Method::ViewOpen,
            poo::ViewOpenParams {
                session_id,
                width: 80,
                height: 24,
            },
        ))
    }

    pub(crate) fn view_operation(
        &self,
        method: Method,
        id: &str,
        params: &Value,
    ) -> Option<ViewOperation> {
        Some(match method {
            Method::ViewOpen => ViewOperation::Open(None, false),
            Method::ViewClose => ViewOperation::Close,
            Method::ViewForm if params["form"] == FORM => ViewOperation::Form {
                scope: self.form_scope(id)?,
                reconcile: self.sessions[id].settings.uncertain,
                model_rev: self.sessions[id].settings.rev,
                superseded: false,
            },
            Method::ViewFormSubmit if params["form"] == FORM => {
                ViewOperation::Submit(self.form_scope(id)?)
            }
            Method::SessionConfigure => ViewOperation::Configure,
            _ => return None,
        })
    }

    pub(crate) fn view_update(&mut self, update: poo::ViewUpdate) -> Commands {
        let Some(view) = &mut self.view else {
            return vec![];
        };
        if view.session != update.session_id || view.retiring {
            return vec![];
        }
        if let Some(snapshot) = &mut view.snapshot {
            let generation = snapshot.generation;
            snapshot.apply(update);
            let settings = &mut self.sessions.get_mut(&view.session).unwrap().settings;
            settings.observe_view(&view.session, snapshot);
            if snapshot.generation != generation {
                settings.snapshot = None;
                return self.read_settings().ok().into_iter().collect();
            }
        } else if let Some((early, replaces)) = self.operations.values_mut().find_map(|op| {
            if op.target.as_ref().is_some_and(|target| {
                target.session == view.session && target.confirmed.by == view.attachment
            }) && let crate::OperationKind::View(ViewOperation::Open(early, replaces)) =
                &mut op.kind
            {
                Some((early, replaces))
            } else {
                None
            }
        }) {
            let snapshot = early.get_or_insert(View {
                generation: 0,
                rev: 0,
                state: None,
            });
            if update.view > snapshot.generation {
                *replaces = false;
            }
            *replaces |= snapshot.apply(update);
        }
        vec![]
    }

    pub(crate) fn view_reply(
        &mut self,
        connection: Connection,
        target: Target,
        op: ViewOperation,
        reply: Reply,
    ) -> Commands {
        let method = reply.method;
        let id = target.session.as_str();
        if matches!(op, ViewOperation::Open(..) | ViewOperation::Close)
            && !self
                .view
                .as_ref()
                .is_some_and(|view| view.session == id && view.attachment == target.confirmed.by)
        {
            return vec![];
        }
        match op {
            ViewOperation::Open(early, replaces) => {
                let Some(view) = &mut self.view else {
                    return vec![];
                };
                if view.session != id {
                    return vec![];
                }
                match reply.outcome {
                    Ok(CallResult::ViewOpen(snapshot)) => {
                        let mut current = View {
                            generation: snapshot.view,
                            rev: snapshot.rev,
                            state: snapshot.state,
                        };
                        if let Some(early) = early
                            && early.generation == current.generation
                            && early.rev > current.rev
                        {
                            current.rev = early.rev;
                            if replaces {
                                current.state = early.state;
                            }
                        }
                        if !view.retiring {
                            self.sessions
                                .get_mut(id)
                                .unwrap()
                                .settings
                                .observe_view(id, &current);
                        }
                        view.opened_by = Some(reply.id);
                        view.snapshot = Some(current);
                        if let Ok(form) = self.read_settings() {
                            return vec![form];
                        }
                    }
                    Err(error) => {
                        let ambiguous = matches!(error, ReplyError::Decode(_));
                        if !view.retiring {
                            self.view_fault = Some(fault(method, error));
                        }
                        if ambiguous {
                            // A malformed success may still have opened a view on the host.
                            view.retiring = true;
                            return vec![close_request(id)];
                        }
                        self.view = None;
                    }
                    _ => unreachable!("view/open reply type"),
                }
            }
            ViewOperation::Close => match reply.outcome {
                Ok(_) => self.view = None,
                Err(error)
                    if matches!(
                        server_code(&error),
                        Some("view_not_open" | "session_closed" | "session_not_found")
                    ) =>
                {
                    self.view = None
                }
                Err(error) => self.view_fault = Some(fault(method, error)),
            },
            ViewOperation::Form {
                scope,
                reconcile,
                model_rev,
                superseded,
            } => {
                if superseded || self.form_scope(id) != Some(scope) {
                    return self.read_settings_for(id);
                }
                let settings = &mut self.sessions.get_mut(id).unwrap().settings;
                let reconciled = reconcile.is_some() && settings.uncertain == reconcile;
                if reconciled && settings.rev > model_rev {
                    return self.read_settings_for(id);
                }
                match reply.outcome {
                    Ok(CallResult::ViewForm(snapshot)) if snapshot.form == FORM => {
                        if reconciled || settings.effective.is_none() {
                            let value = |name| {
                                snapshot
                                    .values
                                    .as_ref()?
                                    .get(name)?
                                    .as_str()
                                    .map(str::to_owned)
                            };
                            settings.effective = Some(Values {
                                chat_model: value("models.chat"),
                                reasoning: value("reasoning"),
                            });
                        }
                        if reconciled {
                            settings.uncertain = None;
                        }
                        settings.snapshot = Some(snapshot);
                        if reconciled
                            || matches!(
                                &settings.error,
                                Some(SettingsError::Wire(
                                    Fault::InvalidReply(Method::ViewForm)
                                        | Fault::Refused {
                                            method: Method::ViewForm,
                                            ..
                                        }
                                ))
                            )
                        {
                            settings.error = None;
                        }
                    }
                    Err(error) => settings.error = Some(SettingsError::Wire(fault(method, error))),
                    _ => settings.error = Some(SettingsError::Wire(Fault::InvalidReply(method))),
                }
            }
            ViewOperation::Submit(scope) => {
                let current = self.form_scope(id);
                let settings = &mut self.sessions.get_mut(id).unwrap().settings;
                let reread = match reply.outcome {
                    Ok(_) => {
                        settings.uncertain = None;
                        settings.draft = None;
                        settings.error = None;
                        settings.refresh_live = current.is_some();
                        current != Some(scope)
                    }
                    Err(ReplyError::Decode(_)) => {
                        settings.lose_submit(connection, reply.id);
                        true
                    }
                    Err(error) => {
                        settings.uncertain = None;
                        settings.error = Some(settings_error(method, error));
                        false
                    }
                };
                if reread && current.is_some() {
                    settings.snapshot = None;
                    // A read sent before settlement cannot refresh the new view.
                    for op in self.operations.values_mut().filter(|op| op.targets(id)) {
                        if let crate::OperationKind::View(ViewOperation::Form {
                            superseded, ..
                        }) = &mut op.kind
                        {
                            *superseded = true;
                        }
                    }
                    return self.read_settings_for(id);
                }
            }
            ViewOperation::Configure => {
                let settings = &mut self.sessions.get_mut(id).unwrap().settings;
                match reply.outcome {
                    Ok(_) => {
                        settings.error = None;
                        settings.refresh_live = true;
                    }
                    Err(error) => settings.error = Some(settings_error(method, error)),
                }
            }
        }
        vec![]
    }

    pub(crate) fn refresh_settings_live(&mut self, id: &str, commands: &mut Commands) {
        if !self.live_enabled() {
            return;
        }
        let Some(s) = self.sessions.get_mut(id) else {
            return;
        };
        if s.settings.refresh_live
            && s.subscribed()
            && s.opening.is_some()
            && !pull_pending(&self.operations, id, s.opening)
        {
            s.settings.refresh_live = false;
            if !commands.iter().any(|cmd| matches!(cmd, Command::Request { method: Method::SessionLiveState, params } if params["session_id"] == id)) {
                commands.push(s.pull(id));
            }
        }
    }
}

fn close_request(id: &str) -> Command {
    request(
        Method::ViewClose,
        poo::ViewCloseParams {
            session_id: id.into(),
        },
    )
}

fn form_request(id: &str) -> Command {
    request(
        Method::ViewForm,
        poo::FormParams {
            session_id: id.into(),
            form: FORM.into(),
        },
    )
}

fn stock_validation_field(message: &str) -> Option<Field> {
    match message {
        // Poo v0.27.0 ui/viewhost/forms.go:281 (only the two known fields).
        "models.chat takes a string" => Some(Field::ChatModel),
        "reasoning takes a string" => Some(Field::Reasoning),
        // forms.go:325 + forms/session.umpire.json:22,28 (the only field with rules).
        "reasoning: the chat model does not control its reasoning: it has no level to set"
        | "reasoning: the chat model does not declare this level" => Some(Field::Reasoning),
        // forms.go:296 uses %q for the entire model name.
        _ => message
            .strip_suffix(" is no chat model of the catalog's")
            .filter(|model| is_quoted(model))
            .map(|_| Field::ChatModel),
    }
}

fn settings_error(method: Method, error: ReplyError) -> SettingsError {
    if let ReplyError::Server(server) = &error {
        match server_code(&error) {
            Some("session_incompatible") => {
                return SettingsError::RequiresFork {
                    reason: Unavailable::ForkUnverified,
                    message: server.message.clone(),
                };
            }
            Some("form_invalid") => {
                // v1 reports one validation failure at a time and has no structured field key.
                let message = &server.message;
                let field = stock_validation_field(message);
                return match field {
                    Some(field) => SettingsError::Field {
                        field,
                        message: message.clone(),
                    },
                    None => SettingsError::InvalidForm {
                        message: message.clone(),
                    },
                };
            }
            _ => {}
        }
    }
    SettingsError::Wire(fault(method, error))
}
