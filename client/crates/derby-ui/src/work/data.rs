//! Project reads are scoped to their owning Project. Tokens are opaque, dates identify ledger days.
use super::Tab;
use chrono::{DateTime, NaiveDate, Utc};
use std::collections::BTreeMap;

#[derive(Clone, Debug, Default)]
pub struct Work {
    pub fetch: Fetch,
    pub activity: Option<Activity>,
    pub tab: Tab,
    pub detail: Option<Detail>,
    pub ledger: Pages<LedgerEntryRef>,
    pub entries: BTreeMap<NaiveDate, LedgerEntry>,
    pub date: Option<NaiveDate>,
    pub tasks: Pages<Task>,
    pub automations: Pages<Automation>,
    pub source: super::source::Source,
    pub git: super::git::Git,
    pub worktrees: Vec<Worktree>,
    pub worktree_id: Option<String>,
}

impl Work {
    pub fn select_worktree(&mut self, id: Option<String>) {
        let id = id.filter(|value| value != "main");
        if self.worktree_id == id {
            return;
        }
        if self.source.editor.as_ref().is_some_and(|e| e.saving) {
            return;
        }
        self.worktree_id = id;
        self.git.clear();
        self.source.clear();
        if self.fetch != Fetch::Fixture {
            self.fetch = Fetch::Refresh;
        }
    }
}

#[derive(Clone, Debug)]
pub struct Worktree {
    pub id: String,
    pub name: String,
    pub path_display: String,
    pub branch: Option<String>,
    pub head_sha: String,
    pub is_main: bool,
    pub dirty: bool,
    pub modified_count: u64,
    pub untracked_count: u64,
    pub merged: bool,
    pub prunable: bool,
}

#[derive(Clone, Debug, Default, PartialEq)]
pub enum Fetch {
    #[default]
    Fixture,
    Refresh,
    More(String),
    Loading,
    Ready,
    Failed(ReadError, Option<String>),
}

#[derive(Clone, Debug, Default)]
pub struct Activity {
    pub ledger: usize,
    pub automations: usize,
    pub tasks: [usize; 4],
}
#[derive(Clone, Debug)]
pub struct Detail {
    pub status_summary: Option<String>,
    pub git_head_sha: Option<String>,
    pub created_at: DateTime<Utc>,
    pub updated_at: DateTime<Utc>,
}

#[derive(Clone, Debug)]
pub struct LedgerEntryRef {
    pub date: NaiveDate,
    pub objective: Option<String>,
    pub updated_at: DateTime<Utc>,
}

#[derive(Clone, Debug)]
pub struct LedgerEntry {
    pub markdown: String,
    pub updated_at: DateTime<Utc>,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum TaskState {
    Open,
    InProgress,
    Blocked,
    Done,
}

impl TaskState {
    pub(super) fn label(self) -> &'static str {
        match self {
            Self::Open => "Open",
            Self::InProgress => "In progress",
            Self::Blocked => "Blocked",
            Self::Done => "Done",
        }
    }
}

#[derive(Clone, Debug)]
pub struct Task {
    pub id: String,
    pub title: String,
    pub state: TaskState,
    pub priority: Option<String>,
    pub created_at: DateTime<Utc>,
    pub updated_at: DateTime<Utc>,
}

#[derive(Clone, Debug)]
pub struct Automation {
    pub id: String,
    pub name: String,
    pub mode: String,
    pub status: Option<String>,
}

#[derive(Clone, Debug, PartialEq)]
pub enum ReadError {
    NotFound(String),
    InvalidPagination(String),
    ServiceUnavailable(String),
    PathNotAllowed(String),
    CapabilityUnavailable(String),
    InvalidRequest(String),
    InvalidSearchPattern(String),
    RequestTooLarge(String),
    ContentTooLarge(String),
}

impl ReadError {
    pub(crate) fn message(&self) -> String {
        let (reason, message) = match self {
            Self::ServiceUnavailable(m) => ("Service unavailable", m),
            Self::NotFound(m) => ("Not found", m),
            Self::InvalidPagination(m) => ("Page unavailable", m),
            Self::PathNotAllowed(m) => ("Path not allowed", m),
            Self::CapabilityUnavailable(m) => ("Capability unavailable", m),
            Self::InvalidRequest(m) => ("Invalid request", m),
            Self::InvalidSearchPattern(m) => ("Invalid search pattern", m),
            Self::RequestTooLarge(m) => ("Request too large", m),
            Self::ContentTooLarge(m) => ("Content too large", m),
        };
        format!("{reason}. {message}")
    }
}

#[derive(Clone, Debug)]
pub struct Page<T> {
    pub items: Vec<T>,
    pub page_size: usize,
    pub next_page_token: Option<String>,
}

#[derive(Clone, Debug)]
pub struct Pages<T> {
    pub items: Vec<T>,
    pub next_page_token: Option<String>,
    pub error: Option<ReadError>,
    // The fixture service consumes each response once, including a retry of the first page.
    pub(crate) responses: BTreeMap<Option<String>, Page<T>>,
}

impl<T> Default for Pages<T> {
    fn default() -> Self {
        Self {
            items: vec![],
            next_page_token: None,
            error: None,
            responses: BTreeMap::new(),
        }
    }
}

impl<T> Pages<T> {
    pub(super) fn all(&self) -> impl Iterator<Item = &T> {
        self.items
            .iter()
            .chain(self.responses.values().flat_map(|p| &p.items))
    }

    pub(crate) fn load(&mut self, token: &Option<String>) {
        if token != &self.next_page_token {
            return;
        }
        if let Some(page) = self.responses.remove(token) {
            self.items.extend(page.items);
            self.next_page_token = page.next_page_token;
            self.error = None;
        } else {
            self.error = Some(ReadError::InvalidPagination(
                "This page is no longer available.".into(),
            ));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::work::{
        git::Section,
        source::{Editor, SourceRead},
    };

    #[test]
    fn select_worktree_preserves_in_flight_save_and_resets_idle_state() {
        let mut work = Work {
            fetch: Fetch::Ready,
            ..Work::default()
        };
        work.source.live = true;
        work.source.selected = Some("README.md".into());
        let mut editor = Editor::new(
            SourceRead {
                path: "README.md".into(),
                preview_text: "old".into(),
                sha256: "abc".into(),
                size_bytes: 3,
                line_count: Some(1),
                media_type: "text/markdown".into(),
                truncated: false,
                updated_at: None,
            },
            None,
        );
        editor.saving = true;
        work.source.editor = Some(editor);
        work.git.section = Section::Branches;
        work.git.expanded = Some("abc123".into());

        work.select_worktree(Some("wt-1".into()));
        assert_eq!(work.worktree_id, None);
        assert!(work.source.editor.as_ref().is_some_and(|e| e.saving));
        assert_eq!(work.fetch, Fetch::Ready);

        work.source.editor.as_mut().unwrap().saving = false;
        work.select_worktree(Some("wt-1".into()));
        assert_eq!(work.worktree_id.as_deref(), Some("wt-1"));
        assert!(work.source.live);
        assert!(work.source.editor.is_none());
        assert!(work.source.selected.is_none());
        assert_eq!(work.git.section, Section::Branches);
        assert!(work.git.expanded.is_none());
        assert_eq!(work.fetch, Fetch::Refresh);
    }
}
