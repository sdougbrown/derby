//! Session-local presentation of ordered history, events and the current native ask.
use rune_kit_core::markdown::AppendableSource;
use std::collections::VecDeque;
use std::sync::atomic::{AtomicU64, Ordering};

#[derive(Default)]
pub struct Transcript {
    pub entries: Vec<Entry>,
    // Present one live server request at a time. History has no authority.
    asks: VecDeque<Ask>,
    answer: Option<Answer>,
    pub(crate) above_tail: bool,
    pub(crate) scroll: std::rc::Rc<std::cell::Cell<rune::ScrollPos>>,
    pub(crate) activity: Vec<Activity>,
    /// The supervisor's run tree hit its row limit, so some runs are hidden.
    pub runs_truncated: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ActivityKind {
    Job,
    Feed,
    Avenor,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Activity {
    pub kind: ActivityKind,
    pub label: String,
    pub detail: String,
    pub waiting: bool,
}

pub enum Entry {
    User(String),
    Message {
        source: AppendableSource,
        streaming: bool,
    },
    Reasoning {
        source: AppendableSource,
        streaming: bool,
        disclosure: Disclosure,
    },
    Attachment(AttachmentMetadata),
    Tool(ToolCall),
    Retired {
        tool: String,
        resolution: Resolution,
    },
    Child {
        runtime_id: String,
        label: String,
        agent: String,
        backend: String,
        model: String,
        status: String,
        phase: String,
        state: RunState,
        waiting: bool,
    },
    Counts {
        running: usize,
        waiting: usize,
    },
    Run(RunRow),
    /// Finished rows folded under one disclosure, per parent.
    RunGroup {
        parent: String,
        rows: Vec<RunRow>,
        disclosure: Disclosure,
    },
    Compaction(Notice),
    Handoff(Notice),
    Generated(SavedOutput),
    Unknown(String),
}

pub struct SavedOutput(pub(crate) String);

impl From<&str> for SavedOutput {
    fn from(raw: &str) -> Self {
        Self(bounded(raw, false).0)
    }
}

pub(crate) fn bounded(raw: &str, more: bool) -> (String, bool) {
    let (bytes, lines) = if more { (8192, 64) } else { (640, 6) };
    let prefix = &raw[..raw.floor_char_boundary(bytes.min(raw.len()))];
    let len = prefix
        .split_inclusive('\n')
        .take(lines)
        .map(str::len)
        .sum::<usize>();
    let mut plain = rune_kit_core::AnsiLog::parse(&prefix[..len]).plain_text();
    if len < raw.len() {
        plain.push('…');
    }
    (plain, len < raw.len())
}

pub enum AttachmentMetadata {
    Pending,
    Complete {
        hash: String,
        media_type: String,
        size: u64,
    },
    Expired,
}

#[derive(Default)]
pub struct Disclosure {
    pub expanded: bool,
    pub more: bool,
}

/// One row of the Avenor run tree in the conversation.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RunRow {
    pub runtime_id: String,
    pub label: String,
    pub agent: String,
    /// The short model id: everything after the last `/`.
    pub model: String,
    pub state: RunState,
    /// The run's newest event sequence, for the inspector's incremental reads.
    pub latest_seq: u64,
    pub usage: Option<RunUsage>,
    pub current_tool: Option<String>,
    pub depth: usize,
    /// True when backed by a supervisor run tree that can open the run inspector.
    pub inspectable: bool,
}

/// Format compact `agent · model` (or fallback `backend`) without dangling separators.
pub(crate) fn format_run_detail(agent: &str, model: &str, backend: &str) -> String {
    match (agent.is_empty(), model.is_empty()) {
        (false, false) => format!("{agent} · {model}"),
        (false, true) => agent.to_owned(),
        (true, false) => model.to_owned(),
        (true, true) => backend.to_owned(),
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct RunUsage {
    pub input: u64,
    pub output: u64,
    pub total: u64,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RunState {
    Working,
    Waiting,
    Permission,
    Done,
    Failed,
    Cancelled,
}

impl RunState {
    pub fn label(self) -> &'static str {
        match self {
            Self::Working => "working",
            Self::Waiting => "waiting",
            Self::Permission => "needs permission",
            Self::Done => "done",
            Self::Failed => "failed",
            Self::Cancelled => "cancelled",
        }
    }

    /// A finished run collapses; the group still shows its state per row.
    pub fn finished(self) -> bool {
        matches!(self, Self::Done | Self::Failed | Self::Cancelled)
    }
}

pub struct Notice {
    pub summary: String,
    pub detail: String,
    pub disclosure: Disclosure,
}

#[derive(Default)]
pub struct ToolCall {
    pub run_id: String,
    pub handle: String,
    pub tool: String,
    pub summary: String,
    pub arguments: String,
    pub result: Option<Result<String, String>>,
    pub disclosure: Disclosure,
}

pub struct Ask {
    pub ask_id: String,
    pub run_id: String,
    pub tool: String,
    pub summary: String,
    /// Only set when the source explicitly identifies this ask's call, never by proximity.
    pub related_handle: Option<String>,
    pub disclosure: Disclosure,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Decision {
    Allow,
    Deny,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Answer {
    pub session_id: String,
    pub ask_id: String,
    pub decision: Decision,
}

pub enum Resolution {
    Allowed,
    Denied,
    Expired,
}

static NEXT_SOURCE: AtomicU64 = AtomicU64::new(1);

impl Entry {
    fn source(delta: &str) -> AppendableSource {
        AppendableSource::with_text(NEXT_SOURCE.fetch_add(1, Ordering::Relaxed), delta)
    }
    pub(crate) fn message(delta: &str, streaming: bool) -> Self {
        Self::Message {
            source: Self::source(delta),
            streaming,
        }
    }
    pub(crate) fn reasoning(delta: &str, streaming: bool) -> Self {
        Self::Reasoning {
            source: Self::source(delta),
            streaming,
            disclosure: Disclosure {
                expanded: true,
                more: false,
            },
        }
    }
}
impl Transcript {
    pub(crate) fn replace_asks(&mut self, asks: impl Iterator<Item = Ask>) {
        let mut old = std::mem::take(&mut self.asks);
        self.answer = None;
        for mut ask in asks {
            if let Some(prev) = old.iter_mut().find(|p| p.ask_id == ask.ask_id) {
                std::mem::swap(&mut ask.disclosure, &mut prev.disclosure)
            }
            self.open(ask)
        }
    }
    pub fn append(&mut self, delta: &str) {
        if let Some(Entry::Message {
            source,
            streaming: true,
        }) = self.entries.last_mut()
        {
            source.append(delta);
        } else {
            // Rune's append proof needs a fresh identity across sessions and reloads.
            self.entries.push(Entry::message(delta, true));
        }
    }

    pub fn finish(&mut self) {
        match self.entries.last_mut() {
            Some(Entry::Message { streaming, .. }) | Some(Entry::Reasoning { streaming, .. }) => {
                *streaming = false
            }
            _ => {}
        }
    }

    /// Stop local replay/projection work without discarding the transcript.
    pub fn stop(&mut self) {
        self.finish();
        while let Some(ask_id) = self.asks.front().map(|ask| ask.ask_id.clone()) {
            self.retire(&ask_id, Resolution::Expired);
        }
    }

    pub fn streaming(&self) -> bool {
        matches!(
            self.entries.last(),
            Some(Entry::Message {
                streaming: true,
                ..
            }) | Some(Entry::Reasoning {
                streaming: true,
                ..
            })
        )
    }

    pub fn open(&mut self, ask: Ask) {
        if !self.asks.iter().any(|a| a.ask_id == ask.ask_id) {
            self.asks.push_back(ask);
        }
    }

    pub fn ask(&self) -> Option<&Ask> {
        self.asks.front()
    }
    pub fn answer(&self) -> Option<&Answer> {
        self.answer.as_ref()
    }

    /// Every Avenor runtime row in this transcript, in order, including
    /// finished rows folded into a run group and feed-backed status children.
    pub fn sub_runs(&self) -> Vec<RunRow> {
        let mut rows = Vec::new();
        for entry in &self.entries {
            match entry {
                Entry::Run(run) => rows.push(run.clone()),
                Entry::RunGroup { rows: group, .. } => rows.extend(group.iter().cloned()),
                Entry::Child {
                    runtime_id,
                    label,
                    agent,
                    backend,
                    model,
                    phase,
                    state,
                    ..
                } => rows.push(RunRow {
                    runtime_id: if runtime_id.is_empty() {
                        format!("child-{}", rows.len())
                    } else {
                        runtime_id.clone()
                    },
                    label: label.clone(),
                    agent: if agent.is_empty() {
                        backend.clone()
                    } else {
                        agent.clone()
                    },
                    model: model.clone(),
                    state: *state,
                    latest_seq: 0,
                    usage: None,
                    current_tool: (!phase.is_empty() && !phase.eq_ignore_ascii_case(state.label()))
                        .then(|| phase.clone()),
                    depth: 0,
                    inspectable: false,
                }),
                _ => {}
            }
        }
        rows
    }

    /// Whether the transcript ends on a failed tool or holds a failed run.
    pub fn errored(&self) -> bool {
        let failed_run = self
            .sub_runs()
            .iter()
            .any(|run| run.state == RunState::Failed);
        let failed_tool = self
            .entries
            .iter()
            .rev()
            .find_map(|entry| match entry {
                Entry::Tool(call) => call.result.as_ref().map(Result::is_err),
                _ => None,
            })
            .unwrap_or(false);
        failed_run || failed_tool
    }

    pub(crate) fn dispatch(&mut self, answer: Answer) {
        if self.answer.is_none() && self.ask().is_some_and(|a| a.ask_id == answer.ask_id) {
            self.answer = Some(answer);
        }
    }

    pub fn retire(&mut self, ask_id: &str, resolution: Resolution) {
        if let Some(index) = self.asks.iter().position(|ask| ask.ask_id == ask_id) {
            let ask = self.asks.remove(index).unwrap();
            if index == 0 {
                self.answer = None;
            }
            self.entries.push(Entry::Retired {
                tool: ask.tool,
                resolution,
            });
        }
    }

    pub fn run_ended(&mut self, run_id: &str) {
        self.finish();
        while let Some(ask) = self.asks.iter().find(|a| a.run_id == run_id) {
            self.retire(&ask.ask_id.clone(), Resolution::Expired);
        }
    }

    pub(crate) fn related_call(&self, ask: &Ask) -> Option<(usize, &str)> {
        let handle = ask.related_handle.as_ref()?;
        let mut calls = self
            .entries
            .iter()
            .enumerate()
            .filter_map(|(i, entry)| match entry {
                Entry::Tool(call)
                    if call.run_id == ask.run_id
                        && &call.handle == handle
                        && call.tool == ask.tool =>
                {
                    Some((i, call.arguments.as_str()))
                }
                _ => None,
            });
        let arguments = calls.next()?;
        calls.next().is_none().then_some(arguments)
    }

    pub(crate) fn disclosure(&mut self, index: usize) -> Option<&mut Disclosure> {
        if index == self.entries.len() {
            return self.asks.front_mut().map(|ask| &mut ask.disclosure);
        }
        match self.entries.get_mut(index)? {
            Entry::Reasoning { disclosure, .. } => Some(disclosure),
            Entry::Tool(call) => Some(&mut call.disclosure),
            Entry::Compaction(n) | Entry::Handoff(n) => Some(&mut n.disclosure),
            Entry::RunGroup { disclosure, .. } => Some(disclosure),
            _ => None,
        }
    }
}
