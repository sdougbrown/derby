use derby_wire::{Event, poo};
use std::collections::HashMap;

#[derive(Debug)]
pub enum Entry {
    Event(Box<Event>),
    History(Box<poo::HistoryItem>),
    Ask(Box<poo::AskParams>),
    AttachmentMetadata(AttachmentMetadata),
}

#[derive(Debug)]
pub struct AttachmentMetadata {
    pub count: i64,
    pub items: Vec<poo::AttachmentMeta>,
    pub status: MetadataStatus,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MetadataStatus {
    Pending,
    Complete,
    MetadataExpired,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq)]
pub(crate) struct InputKey {
    pub(crate) seq: i64,
    pub(crate) input_id: String,
}

#[derive(Debug, Eq, Hash, PartialEq)]
enum Key {
    Tool(String, String),
    Ask(String),
    Input(InputKey),
    Run(String, Lifecycle),
    Job(String, Lifecycle),
}

#[derive(Debug, Eq, Hash, PartialEq)]
enum Lifecycle {
    Start,
    End,
}

impl Entry {
    fn counted_input(&self) -> Option<(InputKey, i64)> {
        let Self::Event(event) = self else {
            return None;
        };
        let (seq, input_id, count) = match event.as_ref() {
            Event::InputQueued(e) if e.attachments.is_none() => {
                (e.seq, &e.input_id, e.attachment_count?)
            }
            Event::InputDelivered(e) if e.attachments.is_none() => {
                (e.seq, &e.input_id, e.attachment_count?)
            }
            _ => return None,
        };
        (count > 0).then(|| {
            (
                InputKey {
                    seq,
                    input_id: input_id.clone(),
                },
                count,
            )
        })
    }

    fn slot(&self) -> Option<(Key, u8)> {
        use Lifecycle::{End, Start};
        let tool =
            |run: &str, handle: &str, slot| Some((Key::Tool(run.into(), handle.into()), slot));
        let ask = |id: &str, slot| Some((Key::Ask(id.into()), slot));
        // The two lifecycle facets carry different data. Keep each in its own
        // slot, and use the session-monotonic call handle for job history,
        // which carries no job ID.
        let run = |id: &str, stage, slot| Some((Key::Run(id.into(), stage), slot));
        let job = |handle: &str, stage, slot| Some((Key::Job(handle.into(), stage), slot));
        match self {
            Self::Event(event) => match event.as_ref() {
                Event::ToolCall(e) => tool(&e.run_id, &e.handle, 0),
                Event::ToolResult(e) => tool(&e.run_id, &e.handle, 1),
                Event::PermissionAsked(e) => ask(&e.ask_id, 0),
                Event::PermissionAnswered(e) => ask(&e.ask_id, 1),
                Event::RunStarted(e) => run(&e.run_id, Start, 1),
                Event::RunSettled(e) => run(&e.run_id, End, 1),
                Event::JobStarted(e) => job(&e.handle, Start, 1),
                Event::JobEnded(e) => job(&e.handle, End, 1),
                _ => None,
            },
            Self::History(item) => match item.type_.as_str() {
                "tool_call" | "tool_result" => tool(
                    item.run_id.as_deref()?,
                    item.handle.as_deref()?,
                    u8::from(item.type_ == "tool_result"),
                ),
                "permission" => ask(item.ask_id.as_deref()?, u8::from(item.decision.is_some())),
                "run_started" => run(item.run_id.as_deref()?, Start, 0),
                "run_settled" => run(item.run_id.as_deref()?, End, 0),
                "job_started" => job(item.handle.as_deref()?, Start, 0),
                "job_ended" => job(item.handle.as_deref()?, End, 0),
                _ => None,
            },
            Self::Ask(params) => ask(&params.ask_id, 2),
            Self::AttachmentMetadata(_) => None,
        }
    }
}

#[derive(Debug, Default)]
pub(crate) struct Transcript {
    rows: Vec<Vec<Entry>>,
    index: HashMap<Key, usize>,
}

impl Transcript {
    pub(crate) fn rows(&self) -> &[Vec<Entry>] {
        &self.rows
    }

    pub(crate) fn metadata(&self, key: &InputKey) -> Option<&AttachmentMetadata> {
        let index = *self.index.get(&Key::Input(key.clone()))?;
        match &self.rows[index][1] {
            Entry::AttachmentMetadata(meta) => Some(meta),
            _ => None,
        }
    }

    pub(crate) fn metadata_mut(&mut self, key: &InputKey) -> Option<&mut AttachmentMetadata> {
        let index = *self.index.get(&Key::Input(key.clone()))?;
        match &mut self.rows[index][1] {
            Entry::AttachmentMetadata(meta) => Some(meta),
            _ => None,
        }
    }

    fn push_input(&mut self, key: InputKey, row: Vec<Entry>) {
        self.index.insert(Key::Input(key), self.rows.len());
        self.rows.push(row);
    }

    /// History and the wire stream use independent cursors. Merge repeated
    /// logical entries without treating the two sequences as comparable.
    pub(crate) fn push(&mut self, entry: Entry) {
        if let Some((key, count)) = entry.counted_input() {
            self.push_input(
                key,
                vec![
                    entry,
                    Entry::AttachmentMetadata(AttachmentMetadata {
                        count,
                        items: vec![],
                        status: MetadataStatus::Pending,
                    }),
                ],
            );
            return;
        }
        if let Some((key, slot)) = entry.slot() {
            let index = *self.index.entry(key).or_insert(self.rows.len());
            if let Some(row) = self.rows.get_mut(index) {
                if let Some(old) = row
                    .iter_mut()
                    .find(|old| old.slot().is_some_and(|(_, s)| s == slot))
                {
                    *old = entry;
                } else {
                    row.push(entry);
                }
                return;
            }
        }
        self.rows.push(vec![entry]);
    }

    pub(crate) fn prepend(&mut self, pages: Vec<Vec<poo::HistoryItem>>, keep_tail: bool) {
        let tail = std::mem::take(self);
        for item in pages.into_iter().rev().flatten() {
            self.push(Entry::History(Box::new(item)));
        }
        if keep_tail {
            for row in tail.rows {
                if let Some((key, _)) = row[0].counted_input() {
                    self.push_input(key, row);
                } else {
                    for entry in row {
                        self.push(entry);
                    }
                }
            }
        }
    }
}
