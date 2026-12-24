//! Native launch flow. Places own the descriptors; only a successful save can switch or remove a host.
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
use derby_hosts::{HostDescriptor, HostId, HostKind, Places, PlacesStore, parse_local_endpoint};
use service::{Local, Task};
use sha2::{Digest, Sha256};
use std::{
    collections::BTreeMap,
    env,
    path::PathBuf,
    sync::{Arc, mpsc},
    thread,
};
pub(crate) use view::{places, screen};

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
    #[cfg_attr(target_os = "ios", allow(dead_code))]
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
    // State.model owns current. The map contains every other live model, never current.
    current: Option<HostId>,
    inactive: BTreeMap<HostId, Model>,
    probes: BTreeMap<HostId, mpsc::Receiver<Local>>,
    pending: Option<Pending>,
    local: Option<Local>,
    message: Option<String>,
}

pub fn boot(wake: impl Fn() + Send + Sync + 'static) -> State {
    #[cfg(not(target_os = "ios"))]
    derby_hosts::migrate_legacy_macos_layout();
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
        #[cfg(not(target_os = "ios"))]
        let socket = service::local_socket();
        #[cfg(target_os = "ios")]
        let socket = None;
        Launch::new(
            PlacesStore::user(),
            state_root(),
            socket,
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
            inactive: BTreeMap::new(),
            probes: BTreeMap::new(),
            page: Page::Chooser,
            form: Default::default(),
            pending: None,
            local: None,
            message: None,
        }
    }

    fn open(mut self, s: &mut State) {
        match self.load() {
            Ok(mut places) => {
                let mut changed = false;
                if let Some(name) = crate::local_host_name() {
                    let legacy: Vec<_> = places
                        .hosts()
                        .iter()
                        .filter(|h| {
                            h.kind == HostKind::Local && h.name == "This computer" && name != h.name
                        })
                        .cloned()
                        .collect();
                    for mut host in legacy {
                        host.name.clone_from(&name);
                        changed |= places.upsert(host).is_ok();
                    }
                }
                if let Some(socket) = &self.socket
                    && let Some(local) = places.local().cloned()
                    && let Ok(endpoint) = derby_hosts::local_endpoint(socket)
                    && local.endpoint != endpoint
                {
                    let mut host = local;
                    host.endpoint = endpoint;
                    changed |= places.upsert(host).is_ok();
                }
                if changed && let Some(store) = &self.store {
                    let _ = store.save(&places);
                }
                self.places = places;
            }
            Err(message) => self.message = Some(message),
        }
        let active = self
            .places
            .active()
            .and_then(|id| self.places.get(id))
            .or_else(|| self.places.hosts().first())
            .filter(|host| cfg!(not(target_os = "ios")) || host.kind == HostKind::Remote)
            .cloned();
        s.launch = Some(Box::new(self));
        let Some(active) = active else {
            #[cfg(not(target_os = "ios"))]
            {
                let l = launch(s);
                match l.default_host() {
                    Ok(host) => l.begin(Task::Ensure, Some(host)),
                    Err(_) => l.begin(Task::Check, None),
                }
            }
            return;
        };
        switch_host(s, active.clone());
        let l = launch(s);
        let Some(root) = &l.root else { return };
        for host in l.places.hosts().iter().filter(|h| h.id != active.id) {
            match host.kind {
                HostKind::Remote => {
                    l.inactive.insert(
                        host.id.clone(),
                        live(host.clone(), root.clone(), l.wake.clone()),
                    );
                }
                HostKind::Local => {
                    l.probes
                        .insert(host.id.clone(), l.run(Task::Check, Some(host)));
                }
            }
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
        if self.store.is_none() && self.root.is_none() && self.current.is_some() {
            // In-memory scene; no desktop profile.
            self.places = next;
            return Ok(());
        }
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
        if let Some(saved) = self.places.local()
            && parse_local_endpoint(&saved.endpoint).ok().as_ref() == self.socket.as_ref()
        {
            return Ok(saved.clone());
        }
        HostDescriptor::local(
            HostId::local(),
            crate::local_host_name().unwrap_or_else(|| "This computer".into()),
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
        let result = self.run(task, connect.as_ref());
        self.pending = Some(Pending {
            task,
            connect,
            result,
        });
    }

    fn run(&self, task: Task, host: Option<&HostDescriptor>) -> mpsc::Receiver<Local> {
        let socket = host
            .and_then(|h| parse_local_endpoint(&h.endpoint).ok())
            .filter(|p| Some(p) != self.socket.as_ref());
        let (send, result) = mpsc::channel();
        let worker = self.worker.clone();
        let wake = self.wake.clone();
        thread::spawn(move || {
            if send.send(worker(task, socket)).is_ok() {
                wake();
            }
        });
        result
    }

    fn connected(&self, id: &HostId) -> bool {
        self.current.as_ref() == Some(id) || self.inactive.contains_key(id)
    }

    #[cfg_attr(target_os = "ios", allow(dead_code))]
    fn local_config_path(&self) -> Option<PathBuf> {
        let dir = self.store.as_ref()?.path().parent()?;
        ["config.json", "local-service.json"]
            .into_iter()
            .map(|name| dir.join(name))
            .find(|path| path.is_file())
    }
}

fn switch_host(s: &mut State, host: HostDescriptor) {
    if let Err(e) = host.validate() {
        launch(s).message = Some(e.to_string());
        return;
    }
    if host.kind == HostKind::Remote || launch(s).connected(&host.id) {
        connect(s, host);
        return;
    }
    let l = launch(s);
    l.page = Page::Chooser;
    l.begin(Task::Ensure, Some(host));
}

fn connect(s: &mut State, host: HostDescriptor) {
    let l = launch(s);
    if l.root.is_none() && !l.connected(&host.id) {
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
    if !l.connected(&host.id) {
        l.inactive.insert(
            host.id.clone(),
            live(host.clone(), l.root.clone().unwrap(), l.wake.clone()),
        );
    }
    l.page = Page::Sessions;
    l.form = Default::default();
    l.pending = None;
    l.message = None;
    s.swap_host(Some(host.id));
    s.drawer = false;
    s.clear_filter();
}

impl State {
    pub(crate) fn hosts(&self) -> impl DoubleEndedIterator<Item = (&HostDescriptor, &Model)> {
        self.launch.iter().flat_map(move |l| {
            l.places.hosts().iter().filter_map(move |host| {
                let model = if self.active_host() == Some(&host.id) {
                    &self.model
                } else {
                    l.inactive.get(&host.id)?
                };
                Some((host, model))
            })
        })
    }

    pub(crate) fn multi_host(&self) -> bool {
        self.launch
            .as_ref()
            .is_some_and(|l| l.current.is_some() && !l.inactive.is_empty())
    }

    pub(crate) fn activate_host(&mut self, id: Option<&HostId>) -> bool {
        if id == self.active_host() {
            return true;
        }
        let Some(id) = id else {
            return false;
        };
        let l = launch(self);
        if !l.inactive.contains_key(id) {
            return false;
        }
        let mut next = l.places.clone();
        if let Err(e) = next
            .set_active(Some(id))
            .map_err(|e| e.to_string())
            .and_then(|_| l.save(next))
        {
            l.message = Some(e);
            l.page = Page::Chooser;
            return false;
        }
        self.swap_host(Some(id.clone()));
        true
    }

    pub(crate) fn filter_inactive(&mut self) {
        if let Some(l) = &mut self.launch {
            for model in l.inactive.values_mut() {
                model.dispatch(crate::Action::Filter(self.filter.text.clone()));
            }
        }
    }

    pub(crate) fn session_filter_inactive(&mut self, filter: crate::model::SessionFilter) {
        if let Some(l) = &mut self.launch {
            for model in l.inactive.values_mut() {
                model.dispatch(crate::Action::SetSessionFilter(filter));
            }
        }
    }

    pub(crate) fn active_host(&self) -> Option<&HostId> {
        self.launch.as_ref()?.current.as_ref()
    }

    pub(crate) fn host_model_mut(&mut self, id: Option<&HostId>) -> Option<&mut Model> {
        if self.active_host() == id {
            Some(&mut self.model)
        } else {
            self.launch.as_mut()?.inactive.get_mut(id?)
        }
    }

    fn swap_host(&mut self, target: Option<HostId>) {
        let l = self.launch.as_mut().unwrap();
        if target == l.current {
            return;
        }
        let view = self.model.view();
        let session_filter = self.model.session_filter();
        let mut next = match &target {
            Some(id) => l.inactive.remove(id).expect("connected host"),
            None => Model::load(vec![], vec![], Default::default()),
        };
        std::mem::swap(&mut self.model, &mut next);
        if target.is_some() {
            if self.model.session_filter() != session_filter {
                self.model
                    .dispatch(crate::Action::SetSessionFilter(session_filter));
            }
            self.model.set_view(view);
            if view == crate::model::ActiveView::NewSession {
                let harness = self.model.new_harness().to_owned();
                self.model.ensure_harness_catalog_for(&harness);
            }
        }
        if let Some(old) = std::mem::replace(&mut l.current, target) {
            next.dispatch(crate::Action::Cancel);
            l.inactive.insert(old, next);
        }
        self.menu_anchor = None;
        self.rename = Default::default();
        self.previews.clear();
    }
}

fn remove(s: &mut State, id: &HostId) -> Result<(), String> {
    let l = launch(s);
    let mut next = l.places.clone();
    next.remove(id);
    let active = l.current.as_ref() == Some(id);
    let replacement = next
        .hosts()
        .iter()
        .find(|h| l.inactive.contains_key(&h.id))
        .map(|h| h.id.clone());
    if active {
        next.set_active(replacement.as_ref())
            .map_err(|e| e.to_string())?;
    }
    l.save(next)?;
    l.probes.remove(id);
    if active {
        s.swap_host(replacement);
    }
    launch(s).inactive.remove(id);
    Ok(())
}

/// Kick off a non-blocking local daemon check when Nodes opens and no status
/// has been observed yet.
pub(crate) fn check_local(s: &mut State) {
    let Some(l) = s.launch.as_deref_mut() else {
        return;
    };
    if l.local.is_none() && l.pending.is_none() {
        l.begin(Task::Check, None);
    }
}

pub(crate) fn set_visible(s: &State, visible: bool) {
    if let Some(l) = s.launch.as_deref() {
        for model in l.inactive.values() {
            model.set_visible(visible);
        }
    }
}

pub(crate) fn poll(s: &mut State) -> bool {
    let mut changed = poll_launch(s);
    changed |= s.model.poll();
    if let Some(l) = &mut s.launch {
        for model in l.inactive.values_mut() {
            changed |= model.poll();
        }
    }
    changed
}

fn poll_launch(s: &mut State) -> bool {
    let Some(l) = s.launch.as_deref_mut() else {
        return false;
    };
    let mut changed = false;
    l.probes.retain(|id, rx| {
        let Ok(local) = rx.try_recv() else {
            return true;
        };
        if local.probe.running
            && local.error.is_none()
            && l.current.as_ref() != Some(id)
            && let Some(host) = l.places.get(id)
        {
            l.inactive.entry(id.clone()).or_insert_with(|| {
                let mut model = live(host.clone(), l.root.clone().unwrap(), l.wake.clone());
                model.dispatch(crate::Action::Filter(s.filter.text.clone()));
                model.dispatch(crate::Action::SetSessionFilter(s.model.session_filter()));
                model
            });
            changed = true;
        }
        false
    });
    let Some(job) = &l.pending else {
        return changed;
    };
    let Ok(local) = job.result.try_recv() else {
        return changed;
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
        update_available: false,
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
        task: Task::Ensure,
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
    l.current = Some(host.id);
    l.page = Page::Menu;
    s.model.status = Some("Connected".into());
}

pub(crate) fn node_scene(s: &mut State) {
    chooser_scene(s);
    s.model.node = Some(derby_wire::NodeCapability { version: 1 });
    s.model.node_info = Some(derby_state::NodeInfoState::Ready(Box::new(
        serde_json::from_value(serde_json::json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
                {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"},
                {"id": "claude", "via": "avenor", "detected": true, "supported": false, "reason": "not yet supported"}
            ],
            "avenor": {"detected": true, "version": "v0.59.0"},
            "paddock": {"detected": true, "version": "0.4.0"},
            "placements": [
                {"id": "sandbox", "description": "Paddock sandbox", "paddock": true},
                {"id": "plain", "description": "Plain wrapper", "paddock": false}
            ],
            "probed_at": "2026-12-22T12:00:00Z"
        }))
        .expect("node fixture"),
    )));
}

pub(crate) fn hosts_scene(s: &mut State, choice: bool) {
    use crate::{fixtures::shared_projects, model::Action, transcript::Entry};
    s.model = shared_projects();
    if !choice {
        s.model.dispatch(Action::Select("b".into()));
        s.model
            .transcript_mut("b")
            .unwrap()
            .entries
            .push(Entry::User(
                "Does the cache survive a restart on Oak Hill?".into(),
            ));
    }
    menu_scene(s);
    let mut studio = shared_projects();
    studio.dispatch(Action::Select("b".into()));
    studio
        .transcript_mut("b")
        .unwrap()
        .entries
        .push(Entry::User("Check the cache on Studio.".into()));
    studio.status = Some(if choice { "Connected" } else { "Offline" }.into());
    let l = launch(s);
    l.inactive.insert(HostId::new("studio").unwrap(), studio);
    l.page = Page::Sessions;
    if choice {
        s.model.dispatch(Action::ShowNewSession);
    }
}
