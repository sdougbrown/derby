use crate::{State, model::Action, work::*};
use chrono::{TimeZone, Utc};

pub(super) fn pages<T>(mut items: Vec<T>) -> Pages<T> {
    let page_size = 6;
    let tail = items.split_off(page_size);
    let next_page_token = Some("after-six".to_owned());
    let mut pages = Pages::default();
    pages.responses.insert(
        None,
        Page {
            items,
            page_size,
            next_page_token: next_page_token.clone(),
        },
    );
    pages.responses.insert(
        next_page_token,
        Page {
            items: tail,
            page_size,
            next_page_token: None,
        },
    );
    pages.load(&None);
    pages
}

pub(super) fn project(id: &str) -> Work {
    let at = |day| Utc.with_ymd_and_hms(2026, 12, day, 16, 22, 0).unwrap();
    let mut work = Work {
        detail: Some(Detail {
            created_at: at(1),
            updated_at: at(14),
            status_summary: None,
            git_head_sha: None,
        }),
        ..Default::default()
    };
    if id != "atlas" {
        return work;
    }
    work.source = super::source::project();
    work.git = super::git::project();
    let detail = work.detail.as_mut().unwrap();
    detail.status_summary = Some("The importer now keeps unchanged routes warm. Verify the cache hit rate after tonight’s import before rolling out the new index.".into());
    detail.git_head_sha = Some(super::git::HEAD.into());
    let mut refs = Vec::new();
    for (i, objective) in [
        "Verify the cache hit rate after the nightly import",
        "Keep unchanged routes warm",
        "Compare route tables before and after importing regional timetables",
        "Trace invalidation across batch boundaries",
        "Record the baseline hit rate",
        "Review the route index",
        "Set up a repeatable import",
        "Collect station identifiers",
    ]
    .into_iter()
    .enumerate()
    {
        let updated_at = at(14 - i as u32);
        let date = updated_at.date_naive();
        refs.push(LedgerEntryRef {
            date,
            objective: Some(objective.to_owned()),
            updated_at,
        });
        let markdown = if i == 0 {
            "## Import check\n\nThe first replay kept **94% of routes** in cache. The remaining misses came from two stations that changed identifiers.\n\n### Before rollout\n\n- Compare the replay with tonight’s import.\n- Check the station aliases in `routes.csv`.\n\n```sql\nSELECT station_id, count(*)\nFROM cache_misses\nGROUP BY station_id;\n```\n\n> Hold the rollout if the hit rate falls below 90%.".to_owned()
        } else {
            format!(
                "## {objective}\n\nSaved the route comparison in `reports/{date}.csv` for the next replay."
            )
        };
        work.entries.insert(
            date,
            LedgerEntry {
                markdown,
                updated_at,
            },
        );
    }
    work.ledger = pages(refs);
    use TaskState::*;
    work.tasks = pages([
        ("Measure misses after tonight’s import", InProgress, Some("High")),
        ("Reconcile station identifiers across the regional forecast archive and the new timetable", Blocked, Some("High")),
        ("Check the stale route fallback", Open, Some("Medium")),
        ("Send the updated runbook to operations", Open, Some("Low")),
        ("Cache routes by identifier", Done, Some("High")),
        ("Replay the December sample", Done, None),
        ("Audit duplicate station codes", Open, Some("Low")),
        ("Compare branch coverage", Done, Some("Medium")),
    ].into_iter().enumerate().map(|(i,(title,state,priority))| Task {
        id: format!("t{i}"), title: title.into(), state, priority: priority.map(String::from), created_at: at(2), updated_at: at(14 - i as u32),
    }).collect());
    work.automations = pages([
        ("Nightly route import", "Enabled", Some("Succeeded")),
        ("Compare regional timetables and station identifiers against the historical archive", "Paused", Some("Waiting")),
        ("Weekly cache report", "Enabled", Some("Succeeded")),
        ("Refresh station aliases", "Enabled", Some("Failed")),
        ("Check route coverage", "Disabled", None),
        ("Archive invalidation logs", "Enabled", Some("Succeeded")),
        ("Publish sample routes", "Paused", Some("Waiting")),
    ].into_iter().enumerate().map(|(i,(name,mode,status))| Automation { id: format!("a{i}"), name: name.into(), mode: mode.into(), status: status.map(String::from) }).collect());
    work
}

pub(super) fn open(s: &mut State, tab: Tab) -> &mut Work {
    s.model.dispatch(Action::OpenWork("atlas".into()));
    let work = s.model.work_mut().unwrap();
    work.tab = tab;
    work
}

pub(super) fn unavailable(s: &mut State) {
    let pages = &mut open(s, Tab::Ledger).ledger;
    pages.responses.insert(
        None,
        Page {
            items: std::mem::take(&mut pages.items),
            page_size: 6,
            next_page_token: pages.next_page_token.take(),
        },
    );
    pages.error = Some(ReadError::ServiceUnavailable(
        "Could not load the ledger. Try again in a moment.".into(),
    ));
}
