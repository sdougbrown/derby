use super::*;
use std::{collections::HashSet, time::Duration};

const LIMIT: i64 = 64;
const MAX_PAGES: usize = 4;

#[derive(Debug, Default)]
pub(super) struct Tail {
    pub pending: Option<RequestId>,
    pages: Pages,
    attempts: u32,
    retry: Option<Duration>,
    accepted: Option<String>,
    include_thinking: bool,
}

pub(super) fn input_run(event: &Event) -> Option<&str> {
    match event {
        Event::RunStarted(e) if e.trigger == "prompt" => Some(&e.run_id),
        Event::InputDelivered(e) => Some(&e.run_id),
        _ => None,
    }
}

fn user(item: &poo::HistoryItem) -> bool {
    matches!(item.type_.as_str(), "message" | "prompt" | "input")
        && matches!(item.role.as_deref(), Some("user") | None)
        && item.text.is_some()
}

// A history seq identifies a record, never a wire event. Within a run, poo
// writes the prompt first, then one user message per delivered input in order.
fn missing<'a>(rows: &'a [Vec<Entry>], accepted: Option<&'a str>) -> Vec<(usize, &'a str)> {
    let mut recorded = HashSet::new();
    for entry in rows.iter().flatten() {
        if let Entry::History(h) = entry
            && user(h)
            && let Some(run) = &h.run_id
        {
            recorded.insert(run.as_str());
        }
    }
    let mut needs = vec![];
    for (i, row) in rows.iter().enumerate() {
        for entry in row {
            if let Entry::Event(event) = entry
                && let Some(run) = input_run(event)
            {
                if matches!(event.as_ref(), Event::RunStarted(_)) && recorded.contains(run) {
                    continue;
                }
                if !row
                    .iter()
                    .any(|e| matches!(e, Entry::History(h) if user(h)))
                {
                    needs.push((i, run));
                }
            }
        }
    }
    if let Some(run) = accepted
        && !recorded.contains(run)
        && !needs.iter().any(|(_, r)| *r == run)
    {
        needs.push((rows.len(), run));
    }
    needs
}

impl Tail {
    pub(super) fn wake(&mut self) {
        self.attempts = 0;
        self.retry = Some(Duration::ZERO);
    }

    pub(super) fn accept(&mut self, run: &str) {
        self.accepted = Some(run.to_owned());
        self.wake();
    }

    fn request(&self, id: &str) -> Command {
        request(
            Method::SessionHistory,
            poo::HistoryParams {
                session_id: id.into(),
                before_seq: self.pages.before,
                limit: Some(LIMIT),
                include_thinking: self.include_thinking.then_some(true),
            },
        )
    }

    pub(super) fn retry_without_thinking(&mut self, id: &str, call: RequestId) -> Option<Command> {
        if self.pending != Some(call) {
            return None;
        }
        self.pending = None;
        self.pages = Pages::default();
        self.include_thinking = false;
        Some(self.request(id))
    }

    pub(super) fn reply(
        &mut self,
        id: &str,
        call: RequestId,
        outcome: Result<CallResult, ReplyError>,
        transcript: &mut Transcript,
    ) -> Commands {
        if self.pending != Some(call) {
            return vec![];
        }
        self.pending = None;
        let Ok(CallResult::SessionHistory(result)) = outcome else {
            self.pages = Pages::default();
            return vec![];
        };
        let items = result.items.unwrap_or_default();
        if items.len() > LIMIT as usize || !valid_page(&items, self.pages.before, result.has_more) {
            self.pages = Pages::default();
            return vec![];
        }
        self.pages.before = items.first().map(|h| h.seq);
        self.pages.pages.push(items);
        let rows = transcript.rows();
        let mut needs = missing(rows, self.accepted.as_deref());
        let known: HashSet<_> = rows
            .iter()
            .flatten()
            .filter_map(|e| match e {
                Entry::History(h) => Some(h.seq),
                _ => None,
            })
            .collect();
        let mut updates = vec![];
        for item in self
            .pages
            .pages
            .iter()
            .rev()
            .flatten()
            .filter(|h| user(h) && !known.contains(&h.seq))
        {
            if let Some(pos) = needs
                .iter()
                .position(|(_, run)| item.run_id.as_deref() == Some(*run))
            {
                let (index, _) = needs.remove(pos);
                updates.push((index, item.clone()));
            }
        }
        if result.has_more && !needs.is_empty() {
            if self.pages.pages.len() < MAX_PAGES {
                return vec![self.request(id)];
            }
            // A page cut through a run can omit its prompt but include a later
            // steer. Do not assign a partial run's input to the wrong event.
            updates.retain(|(_, h)| {
                !needs
                    .iter()
                    .any(|(_, run)| h.run_id.as_deref() == Some(*run))
            });
        }
        if needs.is_empty() {
            self.retry = None;
        }
        for (index, item) in updates {
            transcript.add_prompt(index, item);
        }
        self.pages = Pages::default();
        vec![]
    }
}

impl Store {
    /// Deadline for the selected subscription only. A run can start before
    /// its user record is visible, so even a successful read may need retry.
    pub fn history_deadline(&self) -> Option<Duration> {
        let s = self.session(self.selected_session()?)?;
        if !s.subscribed() || s.pages.is_some() || s.tail.pending.is_some() || s.tail.attempts >= 6
        {
            return None;
        }
        s.tail.retry
    }

    /// Request only the missing inputs. Normal opening/recovery pages take precedence.
    pub fn refresh_history(&mut self, now: Duration) -> Option<Command> {
        if now < self.history_deadline()? {
            return None;
        }
        let id = self.selected.as_deref()?;
        let s = self.sessions.get_mut(id)?;
        if missing(s.rows(), s.tail.accepted.as_deref()).is_empty() {
            s.tail.retry = None;
            return None;
        }
        let include_thinking = !s.skip_thinking;
        let tail = &mut s.tail;
        tail.include_thinking = include_thinking;
        tail.retry = Some(now.saturating_add(Duration::from_millis(250 << tail.attempts)));
        tail.attempts += 1;
        Some(tail.request(id))
    }
}
