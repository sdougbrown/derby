use super::{State, Tab, work};
use crate::work::git::*;
use chrono::{TimeZone, Utc};

pub(super) const HEAD: &str = "eb1ad754fab0d2d6e198ffffbfa2489bbc3bca77";
const CACHE: &str = "src/cache.rs";
const BRANCH: &str = "fix/cache-ttl";
const CHANGE: &str = "diff --git a/src/cache.rs b/src/cache.rs
index 14aa865..8848a31 100644
--- a/src/cache.rs
+++ b/src/cache.rs
@@ -1,7 +1,8 @@
 use crate::Route;
\x20
-const TTL: u64 = 300;
+const TTL: u64 = 600;
\x20
 pub fn keep(route: &Route) -> bool {
-    route.age() < TTL
+    // Keep unchanged routes warm between the nightly timetable imports.
+    route.age() < TTL && !route.changed()
 }
";

pub(super) fn project() -> Git {
    let path = |path: &str, status: &str| PathStatus {
        path: path.into(),
        status: status.into(),
    };
    let status = Status {
        head: Head {
            branch: BRANCH.into(),
            commit_sha: HEAD.into(),
            dirty: true,
        },
        staged: vec![path("docs/import.md", "A"), path(CACHE, "M")],
        unstaged: vec![path("README.md", "M"), path("src/legacy.rs", "D")],
        untracked: vec!["reports/regional-timetable-comparison.csv".into()],
    };
    let mut git = Git::default();
    for (scope, changes) in [
        (
            Scope::Staged,
            [
                ("docs/import.md", "@@ -0,0 +1 @@\n+# Import\n"),
                (CACHE, CHANGE),
            ],
        ),
        (
            Scope::Working,
            [
                (
                    "README.md",
                    "@@ -1 +1,3 @@\n # Atlas\n+\n+Replay a route import with `cargo run`.\n",
                ),
                ("src/legacy.rs", "@@ -1 +0,0 @@\n-mod legacy;\n"),
            ],
        ),
    ] {
        let mut all = String::new();
        for (path, change) in changes {
            let text = if path == CACHE {
                change.into()
            } else {
                format!("diff --git a/{path} b/{path}\n{change}")
            };
            all.push_str(&text);
            git.diffs.insert(
                DiffRequest {
                    scope,
                    path: Some(path.into()),
                },
                Diff::new(HEAD.into(), text, path == CACHE).into(),
            );
        }
        git.diffs.insert(
            DiffRequest { scope, path: None },
            Diff::new(HEAD.into(), all, false).into(),
        );
    }
    git.diffs.insert(
        DiffRequest {
            scope: Scope::Working,
            path: Some(status.untracked[0].clone()),
        },
        Diff::new(HEAD.into(), String::new(), false).into(),
    );
    git.status = Some(status);
    let commits = [
        (
            HEAD,
            "Keep unchanged routes warm across nightly imports",
            Some("Lee Tran"),
        ),
        (
            "7ecfad49166340a97e59a1cd58b9869b14b92124",
            "Record cache misses by station",
            Some("Ada Mason"),
        ),
        (
            "93aaa93cb81d74562138a17d824660e2e2795403",
            "Refresh the regional timetable",
            None,
        ),
        (
            "229b030bfd5d902cbcbdee48234b12d2bff3488c",
            "Read station aliases from routes.csv",
            Some("Lee Tran"),
        ),
        (
            "47deb4468d951fc043424bb8462fe34bd2bd9ab2",
            "Handle overnight routes",
            Some("Ada Mason"),
        ),
        (
            "a14327a31ad2537d718c9302719823603c64faf9",
            "Add a replay command",
            Some("Sam Patel"),
        ),
        (
            "b055dfa3fddf910f226786a173beb8424dfd8e1c",
            "Index routes by identifier",
            Some("Lee Tran"),
        ),
        (
            "56317cd63e787477adaff92bddc8cdb93b79253c",
            "Import sample routes",
            None,
        ),
    ];
    git.branches = Branches {
        current: BRANCH.into(),
        items: [
            ("archive/autumn", 7),
            (BRANCH, 0),
            ("main", 1),
            ("replay/overnight", 4),
        ]
        .map(|(name, i)| Branch {
            name: name.into(),
            is_head: name == BRANCH,
            last_commit_sha: commits[i].0.into(),
        })
        .into(),
    };
    git.log = work::pages(
        commits
            .into_iter()
            .enumerate()
            .map(|(i, (sha, subject, author))| LogEntry {
                commit_sha: sha.into(),
                subject: subject.into(),
                author_name: author.map(String::from),
                committed_at: Utc
                    .with_ymd_and_hms(2026, 12, 14 - i as u32, 16 - i as u32, 22, 5)
                    .unwrap(),
            })
            .collect(),
    );
    git
}

pub(super) fn status(s: &mut State) {
    work::open(s, Tab::Git);
}
pub(super) fn branches(s: &mut State) {
    work::open(s, Tab::Git).git.section = Section::Branches;
}
pub(super) fn log(s: &mut State) {
    work::open(s, Tab::Git).git.section = Section::Log;
}
pub(super) fn diff(s: &mut State) {
    work::open(s, Tab::Git).git.selected = Some(DiffRequest {
        scope: Scope::Staged,
        path: Some(CACHE.into()),
    });
}
pub(super) fn clean(s: &mut State) {
    let status = work::open(s, Tab::Git).git.status.as_mut().unwrap();
    status.head.dirty = false;
    status.staged.clear();
    status.unstaged.clear();
    status.untracked.clear();
}
