//! Room requests from the host to the store. Room state lives in `derby-state`.
use super::*;
use derby_wire::derby::RoomHeadSpec;

pub(super) enum Request {
    List,
    Open {
        room_id: String,
        after_seq: Option<i64>,
    },
    Create {
        name: String,
        working_dir: String,
        heads: Vec<RoomHeadSpec>,
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
    },
    CreateAndSend {
        name: String,
        working_dir: String,
        heads: Vec<RoomHeadSpec>,
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
        prompt: String,
        targets: Vec<String>,
    },
    Promote {
        name: String,
        working_dir: String,
        heads: Vec<RoomHeadSpec>,
    },
    AddHead {
        room_id: String,
        head: RoomHeadSpec,
    },
    RemoveHead {
        room_id: String,
        head: String,
    },
    Send {
        room_id: String,
        text: String,
        targets: Vec<String>,
    },
    Abort {
        room_id: String,
        head: Option<String>,
    },
    AnswerPermission {
        room_id: String,
        head: String,
        ask_id: String,
        decision: String,
    },
    Delete {
        room_id: String,
    },
}

enum PendingOrigin {
    CreateAndSend {
        prompt: String,
        targets: Vec<String>,
    },
    Promote,
}

struct PendingCreate {
    origin: PendingOrigin,
    create_seq_baseline: u64,
}

#[derive(Default)]
pub(super) struct Room {
    pending: Option<PendingCreate>,
    pub creating: bool,
    pub create_error: Option<String>,
    pub promoting: bool,
    pub promote_error: Option<String>,
    pub promote_error_seq: u64,
    pub last_created_room_id: Option<String>,
    pub local_send_failures: BTreeMap<String, derby_state::RoomSendOutcome>,
}

impl Room {
    fn set_promote_error(&mut self, message: String) {
        self.promoting = false;
        self.promote_error = Some(message);
        self.promote_error_seq = self.promote_error_seq.saturating_add(1);
    }

    fn record_local_send_failure(&mut self, room_id: &str, store_seq: u64, message: String) {
        let entry = self
            .local_send_failures
            .entry(room_id.to_owned())
            .or_default();
        entry.seq = entry.seq.max(store_seq).saturating_add(1);
        entry.error = Some(message);
    }

    pub(super) fn merged_send_outcomes(
        &self,
        store_outcomes: &BTreeMap<String, derby_state::RoomSendOutcome>,
    ) -> BTreeMap<String, derby_state::RoomSendOutcome> {
        let mut merged = store_outcomes.clone();
        for (room_id, local) in &self.local_send_failures {
            match merged.get(room_id) {
                Some(store) if store.seq >= local.seq => {}
                _ => {
                    merged.insert(room_id.clone(), local.clone());
                }
            }
        }
        merged
    }

    pub(super) fn fail_request<L: Link>(
        &mut self,
        d: &Core<L>,
        request: &Request,
        message: String,
    ) {
        match request {
            Request::CreateAndSend { .. } => {
                self.creating = false;
                self.create_error = Some(message);
            }
            Request::Promote { .. } => {
                self.set_promote_error(message);
            }
            Request::Send { room_id, .. } => {
                let store_seq = d
                    .store()
                    .room_send_outcomes()
                    .get(room_id)
                    .map_or(0, |o| o.seq);
                self.record_local_send_failure(room_id, store_seq, message);
            }
            _ => {}
        }
    }

    fn fail_pending(&mut self, message: String) {
        let was_promote = self
            .pending
            .as_ref()
            .is_some_and(|pending| matches!(pending.origin, PendingOrigin::Promote));
        self.pending = None;
        if was_promote || self.promoting {
            self.set_promote_error(message);
        } else {
            self.creating = false;
            self.create_error = Some(message);
        }
    }

    pub(super) fn connect<L: Link>(&mut self, d: &mut Core<L>) {
        if !d.store().supports_rooms() || d.store().watched_room().is_some() {
            return;
        }
        let _ = d.dispatch(|s, _| {
            let command = s.request_room_list();
            ((), vec![command])
        });
    }

    pub(super) fn disconnect(&mut self) {
        if self.creating || self.promoting {
            self.fail_pending("Connection lost before the session became ready.".into());
        }
    }

    pub(super) fn submit<L: Link>(
        &mut self,
        d: &mut Core<L>,
        request: Request,
    ) -> Result<(), derby_link::SubmitError> {
        let request = match request {
            Request::CreateAndSend {
                name,
                working_dir,
                heads,
                max_depth,
                max_auto,
                parallel_fanout,
                prompt,
                targets,
            } => {
                if self.pending.is_some() {
                    self.creating = false;
                    self.create_error =
                        Some("Another session creation is already in progress.".into());
                    return Ok(());
                }
                let (create_seq_baseline, _) = d.store().last_created_room();
                let result = d.dispatch(|s, _| {
                    let command = s.request_room_create(
                        &name,
                        &working_dir,
                        &heads,
                        max_depth,
                        max_auto,
                        parallel_fanout,
                    );
                    ((), vec![command])
                });
                return match result {
                    Ok(()) => {
                        self.pending = Some(PendingCreate {
                            origin: PendingOrigin::CreateAndSend { prompt, targets },
                            create_seq_baseline,
                        });
                        self.creating = true;
                        self.create_error = None;
                        Ok(())
                    }
                    Err(error) => {
                        self.creating = false;
                        self.create_error = Some("Could not create session.".into());
                        Err(error)
                    }
                };
            }
            Request::Promote {
                name,
                working_dir,
                heads,
            } => {
                if self.pending.is_some() {
                    self.set_promote_error(
                        "Another session creation is already in progress.".into(),
                    );
                    return Ok(());
                }
                let (create_seq_baseline, _) = d.store().last_created_room();
                let result = d.dispatch(|s, _| {
                    let command =
                        s.request_room_create(&name, &working_dir, &heads, None, None, false);
                    ((), vec![command])
                });
                return match result {
                    Ok(()) => {
                        self.pending = Some(PendingCreate {
                            origin: PendingOrigin::Promote,
                            create_seq_baseline,
                        });
                        self.promoting = true;
                        self.promote_error = None;
                        Ok(())
                    }
                    Err(error) => {
                        self.set_promote_error("Could not add agent to session.".into());
                        Err(error)
                    }
                };
            }
            other => other,
        };
        let send_room_id = match &request {
            Request::Send { room_id, .. } => Some(room_id.clone()),
            _ => None,
        };
        let result = d.dispatch(|s, _| {
            let command = match request {
                Request::List => s.request_room_list(),
                Request::Open { room_id, after_seq } => {
                    s.request_room_get(&room_id, after_seq, true)
                }
                Request::Create {
                    name,
                    working_dir,
                    heads,
                    max_depth,
                    max_auto,
                    parallel_fanout,
                } => s.request_room_create(
                    &name,
                    &working_dir,
                    &heads,
                    max_depth,
                    max_auto,
                    parallel_fanout,
                ),
                Request::CreateAndSend { .. } | Request::Promote { .. } => unreachable!(),
                Request::AddHead { room_id, head } => s.request_room_add_head(&room_id, &head),
                Request::RemoveHead { room_id, head } => {
                    s.request_room_remove_head(&room_id, &head)
                }
                Request::Send {
                    room_id,
                    text,
                    targets,
                } => s.request_room_send(&room_id, &text, &targets),
                Request::Abort { room_id, head } => s.request_room_abort(&room_id, head.as_deref()),
                Request::AnswerPermission {
                    room_id,
                    head,
                    ask_id,
                    decision,
                } => s.request_room_answer_permission(&room_id, &head, &ask_id, &decision),
                Request::Delete { room_id } => s.request_room_delete(&room_id),
            };
            ((), vec![command])
        });
        if result.is_err()
            && let Some(room_id) = send_room_id
        {
            let store_seq = d
                .store()
                .room_send_outcomes()
                .get(&room_id)
                .map_or(0, |o| o.seq);
            self.record_local_send_failure(&room_id, store_seq, "Could not send message.".into());
        }
        result
    }

    pub(super) fn drive<L: Link>(&mut self, d: &mut Core<L>) {
        if self.pending.is_none() {
            return;
        }
        if let Some(error) = d.store().room_create_error().map(str::to_owned) {
            self.fail_pending(format!("Could not create session: {error}"));
            return;
        }
        let (created_seq, created_id) = d.store().last_created_room();
        let baseline = self
            .pending
            .as_ref()
            .map_or(0, |pending| pending.create_seq_baseline);
        if created_seq <= baseline {
            return;
        }
        let Some(room_id) = created_id.map(str::to_owned) else {
            return;
        };
        let Some(pending) = self.pending.take() else {
            return;
        };
        let result = match &pending.origin {
            PendingOrigin::CreateAndSend { prompt, targets } => {
                let prompt = prompt.clone();
                let targets = targets.clone();
                d.dispatch(|s, _| {
                    let commands = vec![
                        s.request_room_get(&room_id, None, true),
                        s.request_room_send(&room_id, &prompt, &targets),
                    ];
                    ((), commands)
                })
            }
            PendingOrigin::Promote => d.dispatch(|s, _| {
                let commands = vec![s.request_room_get(&room_id, None, true)];
                ((), commands)
            }),
        };
        match result {
            Ok(()) => {
                self.last_created_room_id = Some(room_id);
                match pending.origin {
                    PendingOrigin::CreateAndSend { .. } => {
                        self.creating = false;
                        self.create_error = None;
                    }
                    PendingOrigin::Promote => {
                        self.promoting = false;
                        self.promote_error = None;
                    }
                }
            }
            Err(_) => self.pending = Some(pending),
        }
    }
}

impl LiveHost {
    pub fn room_list(&self) {
        self.send(Input::Room(Request::List));
    }

    pub fn open_room(&self, room_id: impl Into<String>, after_seq: Option<i64>) {
        self.send(Input::Room(Request::Open {
            room_id: room_id.into(),
            after_seq,
        }));
    }

    pub fn watch_room(&self, room_id: impl Into<String>, after_seq: Option<i64>) {
        self.open_room(room_id, after_seq);
    }

    pub fn create_room(
        &self,
        name: impl Into<String>,
        working_dir: impl Into<String>,
        heads: Vec<RoomHeadSpec>,
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
    ) {
        self.send(Input::Room(Request::Create {
            name: name.into(),
            working_dir: working_dir.into(),
            heads,
            max_depth,
            max_auto,
            parallel_fanout,
        }));
    }

    pub fn create_room_and_send(&self, request: RoomCreateAndSend) {
        self.send(Input::Room(Request::CreateAndSend {
            name: request.name,
            working_dir: request.working_dir,
            heads: request.heads,
            max_depth: request.max_depth,
            max_auto: request.max_auto,
            parallel_fanout: request.parallel_fanout,
            prompt: request.prompt,
            targets: request.targets,
        }));
    }

    pub fn promote_to_room(
        &self,
        name: impl Into<String>,
        working_dir: impl Into<String>,
        heads: Vec<RoomHeadSpec>,
    ) {
        self.send(Input::Room(Request::Promote {
            name: name.into(),
            working_dir: working_dir.into(),
            heads,
        }));
    }

    pub fn add_room_head(&self, room_id: impl Into<String>, head: RoomHeadSpec) {
        self.send(Input::Room(Request::AddHead {
            room_id: room_id.into(),
            head,
        }));
    }

    pub fn remove_room_head(&self, room_id: impl Into<String>, head: impl Into<String>) {
        self.send(Input::Room(Request::RemoveHead {
            room_id: room_id.into(),
            head: head.into(),
        }));
    }

    pub fn send_room_message(
        &self,
        room_id: impl Into<String>,
        text: impl Into<String>,
        targets: Vec<String>,
    ) {
        self.send(Input::Room(Request::Send {
            room_id: room_id.into(),
            text: text.into(),
            targets,
        }));
    }

    pub fn abort_room(&self, room_id: impl Into<String>, head: Option<String>) {
        self.send(Input::Room(Request::Abort {
            room_id: room_id.into(),
            head,
        }));
    }

    pub fn answer_room_permission(
        &self,
        room_id: impl Into<String>,
        head: impl Into<String>,
        ask_id: impl Into<String>,
        decision: impl Into<String>,
    ) {
        self.send(Input::Room(Request::AnswerPermission {
            room_id: room_id.into(),
            head: head.into(),
            ask_id: ask_id.into(),
            decision: decision.into(),
        }));
    }

    pub fn delete_room(&self, room_id: impl Into<String>) {
        self.send(Input::Room(Request::Delete {
            room_id: room_id.into(),
        }));
    }
}
