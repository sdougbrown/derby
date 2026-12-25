//! The overview's reads and writes. There is no change stream, so every tab
//! reads on its own clock while it is visible and stops when it is hidden.
use super::LiveHost;
use super::work::{Failure, Pending};
use crate::overview::{
    Attention, Conflict, GroupDetail, Groups, Load, Overview, Tab, WorkflowDetail, Workflows, Write,
};
use derby_wire::AvenorCapability;
use derby_wire::CallResult;
use derby_wire::Method;
use derby_wire::derby;
use rune::{TextEdit, Tx};
use serde_json::json;

/// The hub has no change stream; the attention list is a timed poll.
const ATTENTION_EVERY: f64 = 15.0;
/// While the overview is closed, the attention list still polls for the nav dot.
const BACKGROUND_ATTENTION_EVERY: f64 = 30.0;
/// A group's post log is polled while its detail is visible.
const POSTS_EVERY: f64 = 10.0;
/// One hub page.
const PAGE: u64 = 50;

#[derive(Default)]
pub(crate) struct Poller {
    attention: Option<Pending>,
    attention_due: Option<f64>,
    attention_visible: bool,
    background: Option<Pending>,
    background_due: Option<f64>,

    /// The cursor the in-flight list read continues from, if any.
    groups: Option<(Option<String>, Pending)>,
    groups_visible: bool,

    /// The group the in-flight read is for, its `after_seq`, and the read.
    group: Option<(String, u64, Pending)>,
    group_name: Option<String>,
    group_due: Option<f64>,
    write: Option<(Write, Pending)>,

    workflows: Option<Pending>,
    workflows_visible: bool,
    /// The in-flight `workflow_inspect` for one workflow.
    workflow: Option<(String, Pending)>,
    /// The in-flight `workflow_events` after a sequence.
    workflow_events: Option<(String, u64, Pending)>,
    workflow_name: Option<String>,
}

impl Poller {
    pub(crate) fn reset(&mut self) {
        *self = Self::default();
    }

    pub(crate) fn reset_overview(&mut self) {
        let background = self.background.take();
        let background_due = self.background_due.take();
        *self = Self::default();
        self.background = background;
        self.background_due = background_due;
    }

    pub(crate) fn reset_background(&mut self) {
        self.background = None;
        self.background_due = None;
    }

    pub(crate) fn poll_background_attention(
        &mut self,
        host: &LiveHost,
        waiting: &mut bool,
        now: f64,
        tx: &mut Tx,
    ) -> bool {
        let mut changed = false;
        if let Some(mut pending) = self.background.take() {
            match pending.poll() {
                None => self.background = Some(pending),
                Some(reply) => {
                    if let Ok(CallResult::AvenorConversations(result)) = reply {
                        let pending_permission = result
                            .conversations
                            .iter()
                            .any(|row| row.pending_permission);
                        changed = *waiting != pending_permission;
                        *waiting = pending_permission;
                    }
                    self.background_due = Some(now + BACKGROUND_ATTENTION_EVERY);
                }
            }
        }
        if self.background.is_some() {
            return changed;
        }
        let due = match self.background_due {
            Some(due) => due,
            None => {
                let due = now + BACKGROUND_ATTENTION_EVERY;
                self.background_due = Some(due);
                due
            }
        };
        if now < due {
            tx.wake_after(std::time::Duration::from_secs_f64((due - now).max(0.0)));
            return changed;
        }
        self.background = Some(host.request(Method::AvenorConversations, json!({})));
        true
    }

    pub(crate) fn poll(
        &mut self,
        host: &LiveHost,
        overview: &mut Overview,
        capability: Option<AvenorCapability>,
        now: f64,
        tx: &mut Tx,
    ) -> bool {
        let mut changed = false;
        let attention = overview.tab == Tab::Attention;
        if attention != self.attention_visible {
            self.attention_visible = attention;
            self.attention_due = attention.then_some(now);
        }
        if attention {
            changed |= self.read_attention(host, &mut overview.attention, now, tx);
        }
        let groups = overview.tab == Tab::Groups;
        if groups != self.groups_visible {
            self.groups_visible = groups;
            if groups {
                // Opening the board reads it again; the items stay until the reply.
                if overview.groups.load == Load::Ready {
                    overview.groups.load = Load::Refresh;
                }
            } else {
                self.groups = None;
            }
        }
        if groups {
            changed |= self.list_groups(host, &mut overview.groups);
            match overview.groups.detail.as_mut() {
                Some(detail) => changed |= self.group(host, detail, now, tx),
                None => {
                    self.group = None;
                    self.group_name = None;
                    self.group_due = None;
                }
            }
        }
        let workflows = overview.tab == Tab::Workflows;
        if workflows != self.workflows_visible {
            self.workflows_visible = workflows;
            if workflows {
                if overview.workflows.load == Load::Ready {
                    overview.workflows.load = Load::Refresh;
                }
            } else {
                self.workflows = None;
            }
        }
        if workflows {
            changed |= self.list_workflows(host, &mut overview.workflows, capability);
            match overview.workflows.detail.as_mut() {
                Some(detail) => changed |= self.workflow(host, detail),
                None => {
                    self.workflow = None;
                    self.workflow_events = None;
                    self.workflow_name = None;
                }
            }
        }
        changed
    }

    fn list_workflows(
        &mut self,
        host: &LiveHost,
        workflows: &mut Workflows,
        capability: Option<AvenorCapability>,
    ) -> bool {
        if !capability.is_some_and(|capability| capability.workflows) {
            return false;
        }
        let mut changed = false;
        if let Some(mut pending) = self.workflows.take() {
            match pending.poll() {
                None => self.workflows = Some(pending),
                Some(reply) => {
                    apply_workflows(workflows, reply);
                    changed = true;
                }
            }
        }
        if self.workflows.is_some() || workflows.detail.is_some() {
            return changed;
        }
        if !matches!(workflows.load, Load::Idle | Load::Refresh) {
            return changed;
        }
        workflows.load = Load::Loading;
        self.workflows = Some(host.request(Method::AvenorWorkflows, json!({"limit": 100})));
        true
    }

    fn workflow(&mut self, host: &LiveHost, detail: &mut WorkflowDetail) -> bool {
        let mut changed = false;
        if self.workflow_name.as_deref() != Some(detail.workflow_id.as_str()) {
            self.workflow = None;
            self.workflow_events = None;
            self.workflow_name = Some(detail.workflow_id.clone());
            detail.load = Load::Idle;
        }
        if let Some((id, mut pending)) = self.workflow.take() {
            match pending.poll() {
                None => self.workflow = Some((id, pending)),
                Some(reply) => {
                    changed = true;
                    if id == detail.workflow_id && apply_inspect(detail, reply) {
                        let after = detail.latest;
                        let params = json!({
                            "workflow_id": detail.workflow_id,
                            "after_seq": after,
                            "limit": PAGE,
                        });
                        self.workflow_events = Some((
                            detail.workflow_id.clone(),
                            after,
                            host.request(Method::AvenorWorkflowEvents, params),
                        ));
                    }
                }
            }
        }
        if let Some((id, after, mut pending)) = self.workflow_events.take() {
            match pending.poll() {
                None => self.workflow_events = Some((id, after, pending)),
                Some(reply) => {
                    changed = true;
                    if id == detail.workflow_id {
                        apply_events(detail, reply);
                    }
                }
            }
        }
        if self.workflow.is_some()
            || self.workflow_events.is_some()
            || !matches!(detail.load, Load::Idle | Load::Refresh)
        {
            return changed;
        }
        if detail.load == Load::Idle {
            detail.events.clear();
            detail.latest = 0;
        }
        detail.load = Load::Loading;
        let params = json!({"workflow_id": detail.workflow_id});
        self.workflow = Some((
            detail.workflow_id.clone(),
            host.request(Method::AvenorWorkflowInspect, params),
        ));
        true
    }

    fn read_attention(
        &mut self,
        host: &LiveHost,
        attention: &mut Attention,
        now: f64,
        tx: &mut Tx,
    ) -> bool {
        let mut changed = false;
        if let Some(mut pending) = self.attention.take() {
            match pending.poll() {
                None => self.attention = Some(pending),
                Some(reply) => {
                    apply_attention(attention, reply);
                    self.attention_due = Some(now + ATTENTION_EVERY);
                    changed = true;
                }
            }
        }
        if self.attention.is_some() {
            return changed;
        }
        let due = *self.attention_due.get_or_insert(now);
        if attention.load == Load::Refresh || now >= due {
            attention.load = Load::Loading;
            self.attention = Some(host.request(Method::AvenorConversations, json!({})));
            return true;
        }
        tx.wake_after(std::time::Duration::from_secs_f64((due - now).max(0.0)));
        changed
    }

    fn list_groups(&mut self, host: &LiveHost, groups: &mut Groups) -> bool {
        let mut changed = false;
        if let Some((cursor, mut pending)) = self.groups.take() {
            match pending.poll() {
                None => self.groups = Some((cursor, pending)),
                Some(reply) => {
                    apply_groups(groups, cursor.clone(), reply);
                    changed = true;
                }
            }
        }
        if groups.detail.is_some()
            || self.groups.is_some()
            || !matches!(groups.load, Load::Refresh | Load::Idle)
        {
            return changed;
        }
        groups.load = Load::Loading;
        let cursor = groups.cursor.take();
        let params = groups_params(groups, cursor.clone());
        self.groups = Some((cursor, host.request(Method::AvenorGroups, params)));
        true
    }

    fn group(&mut self, host: &LiveHost, detail: &mut GroupDetail, now: f64, tx: &mut Tx) -> bool {
        let mut changed = false;
        if self.group_name.as_deref() != Some(detail.name.as_str()) {
            self.group = None;
            self.write = None;
            self.group_name = Some(detail.name.clone());
            self.group_due = Some(now);
        }
        if let Some((name, after_seq, mut pending)) = self.group.take() {
            match pending.poll() {
                None => self.group = Some((name, after_seq, pending)),
                Some(reply) => {
                    if name == detail.name {
                        apply_group(detail, after_seq == 0, reply);
                    }
                    self.group_due = Some(now + POSTS_EVERY);
                    changed = true;
                }
            }
        }
        if self.write.is_none()
            && let Some(write) = detail.queued.take()
        {
            let (method, params) = write.request(&detail.name);
            self.write = Some((write, host.request(method, params)));
            changed = true;
        }
        if let Some((write, mut pending)) = self.write.take() {
            match pending.poll() {
                None => self.write = Some((write, pending)),
                Some(reply) => {
                    apply_write(detail, write, reply);
                    // A write invalidates the log: read what happened after it.
                    self.group_due = Some(now);
                    changed = true;
                }
            }
        }
        if self.group.is_some() || self.write.is_some() {
            return changed;
        }
        let due = *self.group_due.get_or_insert(now);
        let restart = detail.load == Load::Refresh || detail.load == Load::Idle;
        if !restart && now < due {
            tx.wake_after(std::time::Duration::from_secs_f64((due - now).max(0.0)));
            return changed;
        }
        detail.load = Load::Loading;
        let after_seq = if restart {
            detail.posts.clear();
            detail.latest = 0;
            0
        } else {
            detail.latest
        };
        let params = group_params(&detail.name, after_seq);
        self.group = Some((
            detail.name.clone(),
            after_seq,
            host.request(Method::AvenorGroupRead, params),
        ));
        true
    }
}

impl Write {
    fn request(&self, group: &str) -> (Method, serde_json::Value) {
        match self {
            Self::Post {
                message,
                notify,
                notify_members,
            } => {
                let mut params = json!({"group": group, "message": message});
                if !notify.is_empty() {
                    params["notify"] = json!(notify);
                }
                if *notify_members {
                    params["notify_members"] = json!(true);
                }
                (Method::AvenorGroupPost, params)
            }
            Self::Update {
                summary,
                expected_version,
            } => (
                Method::AvenorGroupUpdate,
                json!({
                    "group": group,
                    "summary": summary,
                    "expected_version": expected_version,
                }),
            ),
            Self::Close { reason } => {
                let mut params = json!({"group": group});
                if let Some(reason) = reason {
                    params["reason"] = json!(reason);
                }
                (Method::AvenorGroupClose, params)
            }
        }
    }
}

fn groups_params(groups: &Groups, cursor: Option<String>) -> serde_json::Value {
    let mut params = json!({
        "scope": "hub",
        "include_closed": groups.include_closed,
        "limit": PAGE,
    });
    if let Some(cursor) = cursor {
        params["cursor"] = json!(cursor);
    }
    params
}

fn group_params(group: &str, after_seq: u64) -> serde_json::Value {
    let mut params = json!({"group": group, "after_seq": after_seq, "limit": PAGE});
    if after_seq == 0 {
        params["tail"] = json!(true);
    }
    params
}

fn apply_attention(attention: &mut Attention, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorConversations(result)) => {
            attention.source = Some(result.source.to_string());
            attention.hub_error = result.hub_error.map(|error| error.to_string());
            attention.rows = result.conversations;
            attention.load = Load::Ready;
        }
        Ok(_) => attention.load = Load::Ready,
        Err(failure) => attention.load = Load::Failed(failure.read().message()),
    }
}

fn apply_groups(groups: &mut Groups, cursor: Option<String>, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorGroups(result)) => {
            if cursor.is_none() {
                groups.items.clear();
            }
            groups.items.extend(result.groups);
            groups.next_cursor = result.next_cursor.map(|cursor| cursor.to_string());
            groups.load = Load::Ready;
        }
        Ok(_) => groups.load = Load::Ready,
        Err(failure) => {
            groups.cursor = cursor;
            groups.load = Load::Failed(failure.read().message());
        }
    }
}

fn apply_workflows(workflows: &mut Workflows, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorWorkflows(result)) => {
            workflows.root = result.root;
            workflows.available = result.available;
            workflows.items = result.workflows;
            workflows.load = Load::Ready;
        }
        Ok(_) => workflows.load = Load::Ready,
        Err(failure) => workflows.load = Load::Failed(failure.read().message()),
    }
}

/// The snapshot landed; the caller then reads the events after `latest`.
fn apply_inspect(detail: &mut WorkflowDetail, reply: Result<CallResult, Failure>) -> bool {
    match reply {
        Ok(CallResult::AvenorWorkflowInspect(snapshot)) => {
            detail.snapshot = Some(snapshot);
            true
        }
        Ok(_) => true,
        Err(failure) => {
            detail.load = Load::Failed(failure.read().message());
            false
        }
    }
}

fn apply_events(detail: &mut WorkflowDetail, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorWorkflowEvents(page)) => {
            let mut latest = detail.latest;
            for event in page.events {
                if event.sequence > latest {
                    latest = event.sequence;
                    detail.events.push(event);
                }
            }
            detail.latest = latest.max(page.latest_seq);
            detail.load = Load::Ready;
        }
        Ok(_) => detail.load = Load::Ready,
        Err(failure) => detail.load = Load::Failed(failure.read().message()),
    }
}

fn apply_group(detail: &mut GroupDetail, full: bool, reply: Result<CallResult, Failure>) {
    match reply {
        Ok(CallResult::AvenorGroupRead(read)) => merge(detail, read, full),
        Ok(_) => detail.load = Load::Ready,
        Err(failure) => detail.load = Load::Failed(failure.read().message()),
    }
}

/// Keep the post log oldest first and drop posts this panel already shows.
fn merge(detail: &mut GroupDetail, mut read: derby::AvenorGroupRead, full: bool) {
    if full {
        detail.posts.clear();
    }
    let mut latest = detail.latest;
    for post in std::mem::take(&mut read.posts) {
        if post.seq > latest {
            latest = post.seq;
            detail.posts.push(post);
        }
    }
    latest = latest.max(read.latest_seq);
    detail.latest = latest;
    detail.read = Some(read);
    detail.load = Load::Ready;
}

fn apply_write(detail: &mut GroupDetail, write: Write, reply: Result<CallResult, Failure>) {
    detail.notice = None;
    match (write, reply) {
        (Write::Post { .. }, Ok(CallResult::AvenorGroupPost(result))) => {
            if let Some(post) = result.post
                && post.seq > detail.latest
            {
                detail.latest = post.seq;
                detail.posts.push(post);
            }
            merge(detail, result.group, false);
            detail.composer = TextEdit::default();
            detail.notify_targets.clear();
        }
        (Write::Update { .. }, Ok(CallResult::AvenorGroupUpdate(read))) => {
            merge(detail, read, false);
            detail.editing = None;
        }
        (Write::Close { .. }, Ok(CallResult::AvenorGroupClose(read))) => {
            merge(detail, read, false);
            detail.closing = false;
        }
        (_, Err(failure)) if failure.code() == Some("version_conflict") => {
            let conflict = failure
                .payload()
                .and_then(|payload| serde_json::from_str::<serde_json::Value>(payload).ok())
                .and_then(|value| {
                    Some(Conflict {
                        summary: value["current_summary"].as_str()?.to_owned(),
                        version: value["current_version"].as_u64()?,
                    })
                });
            match conflict {
                Some(conflict) => {
                    if let Some(read) = &mut detail.read {
                        read.summary_version = conflict.version;
                    }
                    detail.summary_expanded = true;
                    detail.conflict = Some(conflict);
                }
                None => detail.notice = Some("Someone else changed the summary.".into()),
            }
        }
        (_, Err(failure)) => detail.notice = Some(failure.read().message()),
        _ => {}
    }
}
