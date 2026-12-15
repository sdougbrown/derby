//! Native launch flow. The previous connection remains usable until the next place is saved.
#[path = "launch_menu.rs"]
mod menu;
pub(crate) use menu::{menu, trigger};
#[path = "launch_remote.rs"]
mod remote;
#[path = "launch_service.rs"]
mod service;
#[cfg(test)]
#[path = "launch_tests.rs"]
mod tests;
#[path = "launch_view.rs"]
mod view;
use crate::{
    AppearanceStore, Model, State,
    live::{HostManager, state_root},
};
use derby_hosts::{
    HostDescriptor, HostId, HostKind, Places, PlacesStore, default_local_socket,
    parse_local_endpoint,
};
use service::{Local, Task};
use sha2::{Digest, Sha256};
use std::{
    env,
    path::PathBuf,
    sync::{Arc, mpsc},
    thread,
};
pub(crate) use view::screen;

type Wake = Arc<dyn Fn() + Send + Sync>;
type Worker = Arc<dyn Fn(Task, Option<PathBuf>) -> Local + Send + Sync>;

#[derive(PartialEq)]
enum Page {
    Chooser,
    Remote,
    Remove(HostId),
    Menu,
    Sessions,
}

struct Pending {
    task: Task,
    connect: Option<HostDescriptor>,
    result: mpsc::Receiver<Local>,
}

pub(crate) struct Launch {
    store: Option<PlacesStore>,
    places: Places,
    root: Option<PathBuf>,
    socket: Option<PathBuf>,
    wake: Wake,
    worker: Worker,
    page: Page,
    form: remote::Form,
    current: Option<HostDescriptor>,
    pending: Option<Pending>,
    local: Option<Local>,
    message: Option<String>,
}

pub fn boot(wake: impl Fn() + Send + Sync + 'static) -> State {
    let mut s = State::new(Model::load(vec![], vec![], Default::default()));
    s.store = AppearanceStore::user();
    if let Some(store) = &s.store {
        s.appearance = store.load();
    }
    let wake: Wake = Arc::new(wake);
    if let Ok(endpoint) = env::var("DERBY_ENDPOINT") {
        let host = development(endpoint, env::var("DERBY_HOST_ID").ok());
        s.model = live(host, state_root().expect("host state directory"), wake);
    } else {
        Launch::new(
            PlacesStore::user(),
            state_root(),
            default_local_socket().ok(),
            wake,
            Arc::new(service::work),
        )
        .open(&mut s);
    }
    s
}

fn development(endpoint: String, id: Option<String>) -> HostDescriptor {
    let id =
        HostId::new(id.unwrap_or_else(|| format!("{:x}", Sha256::digest(endpoint.as_bytes()))))
            .expect("invalid DERBY_HOST_ID");
    HostDescriptor {
        name: id.to_string(),
        id,
        kind: if endpoint.starts_with("unix:") {
            HostKind::Local
        } else {
            HostKind::Remote
        },
        endpoint,
        identity: None,
    }
}

fn live(host: HostDescriptor, root: PathBuf, wake: Wake) -> Model {
    let mut manager = HostManager::default();
    let id = host.id.clone();
    manager.connect(host, root, move || wake());
    Model::live(manager, id)
}

fn launch(s: &mut State) -> &mut Launch {
    s.launch.as_deref_mut().expect("launch action")
}

impl Launch {
    fn new(
        store: Option<PlacesStore>,
        root: Option<PathBuf>,
        socket: Option<PathBuf>,
        wake: Wake,
        worker: Worker,
    ) -> Self {
        Self {
            store,
            root,
            socket,
            wake,
            worker,
            places: Places::new(),
            current: None,
            page: Page::Chooser,
            form: Default::default(),
            pending: None,
            local: None,
            message: None,
        }
    }

    fn open(mut self, s: &mut State) {
        match self.load() {
            Ok(places) => self.places = places,
            Err(message) => self.message = Some(message),
        }
        let active = self
            .places
            .active()
            .and_then(|id| self.places.get(id))
            .cloned();
        s.launch = Some(Box::new(self));
        match active {
            Some(host) => switch_host(s, host),
            None => launch(s).begin(Task::Check, None),
        }
    }

    fn load(&self) -> Result<Places, String> {
        let store = self.store.as_ref().ok_or("No places directory")?;
        store.load().map_err(|e| {
            format!(
                "{}: {e}. Repair or move this file and retry.",
                store.path().display()
            )
        })
    }

    fn save(&mut self, next: Places) -> Result<(), String> {
        // Don't replace a corrupt file, or a newer edit from another window.
        if self.load()? != self.places {
            return Err("Saved places changed. Reopen Derby to reload them.".into());
        }
        if self.places != next {
            self.store
                .as_ref()
                .unwrap()
                .save(&next)
                .map_err(|e| format!("Cannot save places: {e}"))?;
            self.places = next;
        }
        Ok(())
    }

    fn default_host(&self) -> Result<HostDescriptor, String> {
        HostDescriptor::local(
            HostId::local(),
            "This computer",
            self.socket
                .as_deref()
                .ok_or("No local socket path available")?,
        )
        .map_err(|e| e.to_string())
    }

    fn begin(&mut self, task: Task, connect: Option<HostDescriptor>) {
        if self.pending.is_some() {
            return;
        }
        let socket = connect
            .as_ref()
            .and_then(|h| parse_local_endpoint(&h.endpoint).ok())
            .filter(|p| Some(p) != self.socket.as_ref());
        let (send, result) = mpsc::channel();
        self.pending = Some(Pending {
            task,
            connect,
            result,
        });
        let worker = self.worker.clone();
        let wake = self.wake.clone();
        thread::spawn(move || {
            if send.send(worker(task, socket)).is_ok() {
                wake();
            }
        });
    }
}

fn switch_host(s: &mut State, host: HostDescriptor) {
    if let Err(e) = host.validate() {
        launch(s).message = Some(e.to_string());
        return;
    }
    if host.kind == HostKind::Remote {
        connect(s, host);
        return;
    }
    let l = launch(s);
    l.page = Page::Chooser;
    l.begin(Task::Check, Some(host));
}

fn connect(s: &mut State, host: HostDescriptor) {
    let l = launch(s);
    let Some(root) = l.root.clone() else {
        l.message = Some("No host state directory".into());
        return;
    };
    let mut next = l.places.clone();
    if next
        .get(&host.id)
        .is_some_and(|old| old.endpoint != host.endpoint)
    {
        l.message = Some(format!("{} is already used by another place.", host.id));
        return;
    }
    let edit = next
        .upsert(host.clone())
        .and_then(|_| next.set_active(Some(&host.id)));
    if let Err(e) = edit.map_err(|e| e.to_string()).and_then(|_| l.save(next)) {
        l.message = Some(e);
        return;
    }
    l.current = Some(host.clone());
    l.page = Page::Sessions;
    l.form = Default::default();
    l.pending = None;
    l.message = None;
    let model = live(host, root, l.wake.clone());
    *s = State {
        appearance: s.appearance,
        store: s.store.take(),
        launch: s.launch.take(),
        ..State::new(model)
    };
}

pub(crate) fn poll(s: &mut State) -> bool {
    let Some(l) = s.launch.as_deref_mut() else {
        return false;
    };
    let Some(job) = &l.pending else {
        return false;
    };
    let Ok(local) = job.result.try_recv() else {
        return false;
    };
    let job = l.pending.take().unwrap();
    let ready = local.probe.running && local.error.is_none();
    if let Some(host) = &job.connect
        && !ready
        && l.default_host().is_ok_and(|h| h.endpoint != host.endpoint)
    {
        l.message = Some(format!(
            "{}: {}",
            host.name,
            local
                .probe
                .reason
                .map_or_else(|| "Not running".into(), |r| r.to_string())
        ));
        l.begin(Task::Check, None);
        return true;
    }
    l.local = Some(local);
    if ready && let Some(host) = job.connect {
        connect(s, host);
    }
    true
}

pub(crate) fn chooser_scene(s: &mut State) {
    let stopped = || Local {
        missing_binary: false,
        probe: derby_hosts::LocalProbe {
            installed: true,
            ..Default::default()
        },
        error: None,
    };
    let mut l = Launch::new(
        None,
        None,
        Some("/run/derby/derbyd.sock".into()),
        Arc::new(|| {}),
        Arc::new(move |_, _| stopped()),
    );
    let host = HostDescriptor::remote(
        HostId::new("studio").unwrap(),
        "Studio",
        "wss://studio.tailnet.ts.net/ws",
        Some("Work".into()),
    )
    .unwrap();
    l.places.upsert(host).unwrap();
    l.local = Some(stopped());
    s.launch = Some(Box::new(l));
}

pub(crate) fn remote_scene(s: &mut State) {
    chooser_scene(s);
    let l = launch(s);
    l.page = Page::Remote;
    l.form.name.text = "Workshop".into();
    l.form.address.text = "http://workshop/ws".into();
    l.form.error = l.form.descriptor(&l.places).err();
}

pub(crate) fn working_scene(s: &mut State) {
    chooser_scene(s);
    launch(s).pending = Some(Pending {
        task: Task::Install,
        connect: None,
        result: mpsc::channel().1,
    });
}

pub(crate) fn menu_scene(s: &mut State) {
    chooser_scene(s);
    let l = launch(s);
    let host = HostDescriptor::remote(
        HostId::new("oak").unwrap(),
        "Oak Hill",
        "wss://oak.tailnet.ts.net/ws",
        None,
    )
    .unwrap();
    l.places.upsert(host.clone()).unwrap();
    l.places.set_active(Some(&host.id)).unwrap();
    l.current = Some(host);
    l.page = Page::Menu;
    s.model.status = Some("Connected".into());
}
