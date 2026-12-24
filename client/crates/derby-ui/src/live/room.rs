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
    AddHead {
        room_id: String,
        head: RoomHeadSpec,
    },
    Send {
        room_id: String,
        text: String,
        targets: Vec<String>,
    },
    Abort {
        room_id: String,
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

struct PendingCreate {
    prompt: String,
    targets: Vec<String>,
    baseline: Option<String>,
}

#[derive(Default)]
pub(super) struct Room {
    pending: Option<PendingCreate>,
    pub creating: bool,
    pub create_error: Option<String>,
}

impl Room {
    pub(super) fn fail(&mut self, message: String) {
        self.pending = None;
        self.creating = false;
        self.create_error = Some(message);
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
        if self.creating {
            self.fail("Connection lost before the room became ready.".into());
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
                    return Ok(());
                }
                let baseline = d
                    .store()
                    .watched_room()
                    .map(|watched| watched.detail.room_id.to_string());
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
                            prompt,
                            targets,
                            baseline,
                        });
                        self.creating = true;
                        self.create_error = None;
                        Ok(())
                    }
                    Err(error) => {
                        self.fail("Could not create room.".into());
                        Err(error)
                    }
                };
            }
            other => other,
        };
        d.dispatch(|s, _| {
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
                Request::CreateAndSend { .. } => unreachable!(),
                Request::AddHead { room_id, head } => s.request_room_add_head(&room_id, &head),
                Request::Send {
                    room_id,
                    text,
                    targets,
                } => s.request_room_send(&room_id, &text, &targets),
                Request::Abort { room_id } => s.request_room_abort(&room_id),
                Request::AnswerPermission {
                    room_id,
                    head,
                    ask_id,
                    decision,
                } => s.request_room_answer_permission(&room_id, &head, &ask_id, &decision),
                Request::Delete { room_id } => s.request_room_delete(&room_id),
            };
            ((), vec![command])
        })
    }

    pub(super) fn drive<L: Link>(&mut self, d: &mut Core<L>) {
        if self.pending.is_none() {
            return;
        }
        if let Some(error) = d.store().room_create_error().map(str::to_owned) {
            self.fail(format!("Could not create room: {error}"));
            return;
        }
        let Some(watched) = d.store().watched_room() else {
            return;
        };
        let room_id = watched.detail.room_id.to_string();
        let baseline = self
            .pending
            .as_ref()
            .and_then(|pending| pending.baseline.as_deref());
        if baseline == Some(room_id.as_str()) {
            return;
        }
        let Some(pending) = self.pending.take() else {
            return;
        };
        let prompt = pending.prompt.clone();
        let targets = pending.targets.clone();
        let result = d.dispatch(|s, _| {
            let commands = vec![
                s.request_room_get(&room_id, None, true),
                s.request_room_send(&room_id, &prompt, &targets),
            ];
            ((), commands)
        });
        match result {
            Ok(()) => {
                self.creating = false;
                self.create_error = None;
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

    pub fn add_room_head(&self, room_id: impl Into<String>, head: RoomHeadSpec) {
        self.send(Input::Room(Request::AddHead {
            room_id: room_id.into(),
            head,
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

    pub fn abort_room(&self, room_id: impl Into<String>) {
        self.send(Input::Room(Request::Abort {
            room_id: room_id.into(),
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
