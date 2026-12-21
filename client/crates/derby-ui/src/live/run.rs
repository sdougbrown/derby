//! One supervisor runtime's event window and terminal output, opened from a run
//! row. The tree's `latest_seq` is the follow-up watermark: every re-pulled tree
//! that moves it forward asks for the events after the last one seen.
use super::LiveHost;
use super::work::{Failure, Pending};
use crate::transcript::RunRow;
use derby_wire::derby;
use derby_wire::{CallResult, Method};
use serde_json::json;

/// The supervisor answers with at most this many events, and only the newest.
const WINDOW: u64 = 200;

#[derive(Clone, Copy)]
enum Read {
    Events { after_seq: u64 },
    Result,
}

#[derive(Default)]
pub(crate) struct Inspector {
    open: Option<Open>,
}

struct Open {
    session: String,
    runtime_id: String,
    row: RunRow,
    events: Vec<derby::AvenorRunEvent>,
    latest: u64,
    /// The first page filled the window, so earlier events exist but have no read.
    window_full: bool,
    output: Option<String>,
    truncated: bool,
    error: Option<String>,
    pending: Option<(Read, Pending)>,
    started: bool,
    asked_result: bool,
}

impl Inspector {
    pub fn session(&self) -> Option<&str> {
        self.open.as_ref().map(|open| open.session.as_str())
    }

    pub fn row(&self) -> Option<&RunRow> {
        self.open.as_ref().map(|open| &open.row)
    }

    pub fn events(&self) -> &[derby::AvenorRunEvent] {
        self.open
            .as_ref()
            .map(|open| open.events.as_slice())
            .unwrap_or_default()
    }

    pub fn output(&self) -> Option<&str> {
        self.open.as_ref().and_then(|open| open.output.as_deref())
    }

    pub fn truncated_output(&self) -> bool {
        self.open.as_ref().is_some_and(|open| open.truncated)
    }

    pub fn error(&self) -> Option<&str> {
        self.open.as_ref().and_then(|open| open.error.as_deref())
    }

    pub fn window_full(&self) -> bool {
        self.open.as_ref().is_some_and(|open| open.window_full)
    }

    pub fn open(&mut self, session: &str, row: RunRow) {
        self.open = Some(Open::new(session, row));
    }

    pub fn close(&mut self) {
        self.open = None;
    }

    /// Drive the read window. `row` is the tree's current row for this run, when
    /// the view still has one.
    pub fn poll(&mut self, host: &LiveHost, row: Option<&RunRow>) {
        let Some(open) = &mut self.open else {
            return;
        };
        if let Some(row) = row {
            open.row.state = row.state;
            open.row.latest_seq = row.latest_seq;
            open.row.current_tool.clone_from(&row.current_tool);
            if let Some(usage) = row.usage {
                open.row.usage = Some(usage);
            }
        }
        if let Some((read, mut pending)) = open.pending.take() {
            match pending.poll() {
                None => open.pending = Some((read, pending)),
                Some(reply) => open.receive(read, reply),
            }
        }
        if open.pending.is_some() {
            return;
        }
        let events = if !open.started {
            Some(Read::Events { after_seq: 0 })
        } else if open.row.latest_seq > open.latest {
            Some(Read::Events {
                after_seq: open.latest,
            })
        } else {
            None
        };
        if let Some(read) = events {
            open.ask(host, read);
            return;
        }
        if open.row.state.finished() && !open.asked_result {
            open.ask(host, Read::Result);
        }
    }
}

/// A populated inspector for a fixture scene. Scenes render without a host.
pub(crate) fn seeded(
    session: &str,
    row: RunRow,
    events: serde_json::Value,
    output: Option<&str>,
) -> Inspector {
    let mut open = Open::new(session, row);
    open.started = true;
    open.asked_result = output.is_some();
    open.events = serde_json::from_value(events).unwrap_or_default();
    open.latest = open.events.last().map_or(0, |event| event.seq);
    open.output = output.map(str::to_owned);
    Inspector { open: Some(open) }
}

impl Open {
    fn new(session: &str, row: RunRow) -> Self {
        Self {
            session: session.into(),
            runtime_id: row.runtime_id.clone(),
            row,
            events: Vec::new(),
            latest: 0,
            window_full: false,
            output: None,
            truncated: false,
            error: None,
            pending: None,
            started: false,
            asked_result: false,
        }
    }

    fn ask(&mut self, host: &LiveHost, read: Read) {
        let params = match read {
            Read::Events { after_seq } => {
                self.started = true;
                json!({
                    "session_id": self.session,
                    "runtime_id": self.runtime_id,
                    "after_seq": after_seq,
                    "limit": WINDOW,
                })
            }
            Read::Result => {
                self.asked_result = true;
                json!({"session_id": self.session, "runtime_id": self.runtime_id})
            }
        };
        let method = match read {
            Read::Events { .. } => Method::AvenorRunEvents,
            Read::Result => Method::AvenorRunResult,
        };
        self.pending = Some((read, host.request(method, params)));
    }

    fn receive(&mut self, read: Read, reply: Result<CallResult, Failure>) {
        let result = match reply {
            Ok(CallResult::AvenorRunEvents(page)) => {
                if let Read::Events { after_seq } = read {
                    self.window_full = after_seq == 0 && page.events.len() as u64 >= WINDOW;
                }
                for event in page.events {
                    if event.seq > self.latest {
                        self.latest = event.seq;
                        self.events.push(event);
                    }
                }
                self.latest = self.latest.max(page.latest_seq);
                Ok(())
            }
            Ok(CallResult::AvenorRunResult(output)) => {
                self.output = Some(output.final_output.as_str().to_owned());
                self.truncated = output.truncated;
                Ok(())
            }
            Ok(_) => Ok(()),
            Err(failure) => Err(failure.read().message()),
        };
        self.error = result.err();
    }
}
