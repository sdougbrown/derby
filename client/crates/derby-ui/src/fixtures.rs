use crate::{State, model::*};

fn session(id: &str, title: &str, project: Option<&str>) -> Session {
    Session {
        id: id.into(),
        title: title.into(),
        project_id: project.map(String::from),
        can_fork: true,
    }
}

pub fn projects() -> Model {
    let projects = ["atlas", "quarry", "tide"].map(|name| Project {
        id: name.into(),
        name: name.into(),
        path: format!("~/Code/{name}"),
    });
    let sessions = vec![
        session("a", "Index the route table", Some("atlas")),
        session("b", "Review cache invalidation", Some("atlas")),
        session("c", "Update the setup guide", Some("atlas")),
        session("d", "Trace a flaky migration", Some("quarry")),
        session("e", "Extract the SQL parser", Some("quarry")),
        session("f", "Compare tide forecasts", Some("tide")),
        session("g", "Check shell startup time", None),
        session("h", "Triage build warnings", None),
    ];
    Model::load(projects.into(), sessions, Default::default())
}

fn selected(s: &mut State) {
    s.model.dispatch(Action::Select("b".into()));
}

pub type Scene = (&'static str, fn(&mut State));
pub const SCENES: &[Scene] = &[
    ("sidebar-empty", |s| {
        s.model = Model::load(vec![], vec![], Default::default())
    }),
    ("sidebar-projects", |_| {}),
    ("sidebar-selected", selected),
    ("menu-open", |s| {
        selected(s);
        s.menu_anchor = Some("session-actions".into());
    }),
    ("silks-sheet", |s| {
        selected(s);
        drop(s.silks.open());
    }),
    ("silks-cobalt", |s| {
        selected(s);
        s.appearance.accent = derby_theme::Accent::Cobalt;
        s.appearance.density = derby_theme::Density::Compact;
        s.appearance.font_size = derby_theme::FontSize::Large;
        drop(s.silks.open());
    }),
    ("sidebar-renaming", |s| {
        selected(s);
        s.begin("b", Mode::Rename);
        s.rename.text = "Review cache eviction".into();
    }),
    ("sidebar-delete-confirm", |s| {
        selected(s);
        s.begin("b", Mode::Delete);
    }),
    ("sidebar-bind", |s| {
        s.model.dispatch(Action::Select("g".into()));
        s.begin("g", Mode::Bind);
    }),
    ("sidebar-long-names", |s| {
        let name = "regional-forecast-archive-and-historical-comparison-tools";
        s.model = Model::load(
            vec![Project {
                id: "tide".into(),
                name: name.into(),
                path: format!("~/Code/{name}"),
            }],
            vec![session(
                "b",
                "Reconcile station identifiers across the forecast archive and the historical records after importing the new sensor network",
                Some("tide"),
            )],
            Default::default(),
        );
        selected(s);
    }),
    ("sidebar-long-list", |s| {
        s.model.page(
            (0..10000)
                .map(|n| {
                    session(
                        &format!("run-{n:04}"),
                        &format!("Route comparison {n:04}"),
                        Some("atlas"),
                    )
                })
                .collect(),
        );
        selected(s);
    }),
];
