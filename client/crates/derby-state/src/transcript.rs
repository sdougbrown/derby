use derby_wire::{Event, poo};
use std::collections::HashMap;

#[derive(Debug)]
pub enum Entry {
    Event(Box<Event>),
    History(Box<poo::HistoryItem>),
    Ask(Box<poo::AskParams>),
}

#[derive(Debug, Eq, Hash, PartialEq)]
enum Key {
    Tool(String, String),
    Ask(String),
}

impl Entry {
    fn slot(&self) -> Option<(Key, u8)> {
        let tool =
            |run: &str, handle: &str, slot| Some((Key::Tool(run.into(), handle.into()), slot));
        let ask = |id: &str, slot| Some((Key::Ask(id.into()), slot));
        match self {
            Self::Event(event) => match event.as_ref() {
                Event::ToolCall(e) => tool(&e.run_id, &e.handle, 0),
                Event::ToolResult(e) => tool(&e.run_id, &e.handle, 1),
                Event::PermissionAsked(e) => ask(&e.ask_id, 0),
                Event::PermissionAnswered(e) => ask(&e.ask_id, 1),
                _ => None,
            },
            Self::History(item) => match item.type_.as_str() {
                "tool_call" | "tool_result" => tool(
                    item.run_id.as_deref()?,
                    item.handle.as_deref()?,
                    u8::from(item.type_ == "tool_result"),
                ),
                "permission" => ask(item.ask_id.as_deref()?, u8::from(item.decision.is_some())),
                _ => None,
            },
            Self::Ask(params) => ask(&params.ask_id, 2),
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

    /// Poo v0.27.0, “Openings and the history boundary”: a continuation can
    /// repeat a recorded call or ask. Merge its facets into the original row.
    pub(crate) fn push(&mut self, entry: Entry) {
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
            for entry in tail.rows.into_iter().flatten() {
                self.push(entry);
            }
        }
    }
}
