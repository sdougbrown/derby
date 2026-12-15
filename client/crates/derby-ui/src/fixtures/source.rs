use super::{State, Tab, work};
use crate::work::{Pages, source::*};
use sha2::{Digest, Sha256};

const PATH: &str = "src/cache.rs";
const CODE: &str = "use crate::Route;\n\nconst TTL: u64 = 600;\n\npub fn keep(route: &Route) -> bool {\n    // Keep unchanged routes warm between the nightly timetable imports.\n    route.age() < TTL && !route.changed()\n}\n";

fn file(path: &str, text: &str) -> SourceRead {
    SourceRead {
        path: path.into(),
        preview_text: text.into(),
        sha256: format!("{:x}", Sha256::digest(text.as_bytes())),
        size_bytes: text.len() as u64,
        line_count: Some(text.lines().count() as u64),
        media_type: "text/plain; charset=utf-8".into(),
        truncated: false,
        updated_at: None,
    }
}

pub(super) fn project() -> Source {
    let mut source = Source::default();
    for (path, text) in [
        ("Cargo.toml", "[package]\nname = \"atlas\"\n"),
        (
            "README.md",
            "# Atlas\n\nReplay a route import with `cargo run`.\n",
        ),
        (
            "docs/import.md",
            "# Import\n\nCheck the route count after each replay.\n",
        ),
        ("map.png", ""),
        (
            "routes.csv",
            "id,origin,destination\n193,Richmond,Kew\n205,Waterloo,Clapham\n",
        ),
        (PATH, CODE),
        (
            "src/import.rs",
            "use crate::cache;\n\nfn import(route: Route) {\n    if cache::keep(&route) { return; }\n    persist(route);\n}\n",
        ),
        (
            "src/lib.rs",
            "mod cache;\nmod import;\nmod route;\n\npub use route::Route;\n",
        ),
        (
            "src/route.rs",
            "pub struct Route {\n    id: u64,\n    updated: u64,\n}\n",
        ),
        ("tools.sh", "#!/bin/sh\ncargo test\n"),
    ] {
        let mut read = file(path, text);
        if path == "map.png" {
            read.media_type = "image/png".into();
            read.size_bytes = 28012;
            read.line_count = None;
        }
        if path == "routes.csv" {
            read.truncated = true;
            read.size_bytes = 2390821;
            read.line_count = None;
        }
        source.files.insert(path.into(), read);
    }
    for (directory, paths) in [
        (
            "",
            vec![
                "Cargo.toml",
                "README.md",
                "docs",
                "map.png",
                "routes.csv",
                "src",
                "tests",
                "tools.sh",
            ],
        ),
        ("docs", vec!["docs/import.md"]),
        (
            "src",
            vec![PATH, "src/import.rs", "src/lib.rs", "src/route.rs"],
        ),
        ("tests", vec![]),
    ] {
        let entries = paths
            .into_iter()
            .map(|path| SourceEntry {
                name: path.rsplit('/').next().unwrap().into(),
                path: path.into(),
                directory: !source.files.contains_key(path),
                size_bytes: source.files.get(path).map(|f| f.size_bytes),
                modified_at: None,
            })
            .collect();
        let pages = if directory.is_empty() {
            work::pages(entries)
        } else {
            Pages {
                items: entries,
                ..Default::default()
            }
        };
        source.directories.insert(directory.into(), pages);
    }
    source
}

pub(super) fn browse(s: &mut State) {
    work::open(s, Tab::Source).source.selected = Some("README.md".into());
}
pub(super) fn search(s: &mut State) {
    let source = &mut work::open(s, Tab::Source).source;
    source.query = rune::TextEdit::new("route");
    source.search();
    source.results.as_mut().unwrap().as_mut().unwrap().timed_out = true;
}
pub(super) fn truncated(s: &mut State) {
    work::open(s, Tab::Source).source.open("routes.csv", None);
}
pub(super) fn dirty(s: &mut State) {
    let source = &mut work::open(s, Tab::Source).source;
    source.directory = "src".into();
    source.open(PATH, None);
    source.editor.as_mut().unwrap().draft = rune::TextEdit::new(CODE.replace("600", "900"));
}
pub(super) fn stale(s: &mut State) {
    dirty(s);
    let source = &mut s.model.work_mut().unwrap().source;
    let mut latest = file(PATH, &CODE.replace("600", "300"));
    latest.updated_at = Some("2026-12-14T16:22:00Z".parse().unwrap());
    source.files.insert(PATH.into(), latest);
    source.save("atlas", false, 0);
}
