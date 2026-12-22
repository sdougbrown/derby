use super::*;
use crate::model::Model;
use derby_link::{Waker, WebLink};
use std::{cell::Cell, rc::Rc};

// One page, one pump. Socket callbacks and UI input only mark it ready;
// Rune owns projection and all changes to the model, including timed retries.
pub struct LiveHost {
    pub descriptor: HostDescriptor,
    pub(crate) transfer: derby_link::WebTransfer,
    pub(crate) handle: rune::AppHandle<crate::State>,
    signal: Waker,
    tx: mpsc::Sender<Input>,
    visible: Cell<bool>,
    poll: Box<dyn FnMut(&mut rune::Tx) -> Option<Snapshot>>,
}

impl LiveHost {
    pub(crate) fn boot(handle: rune::AppHandle<crate::State>) -> Result<Model, &'static str> {
        let link = WebLink::new("/ws", NonZeroUsize::new(1024 * 1024).unwrap())
            .map_err(|_| "Open Derby on its own HTTPS origin without credentials")?;
        let id = HostId::new(journal::key(link.endpoint())).map_err(|_| "Invalid host ID")?;
        let descriptor = HostDescriptor::remote(id.clone(), "Derby", link.endpoint(), None)
            .map_err(|_| "Invalid host")?;
        let ready = Rc::new(Cell::new(true));
        let signal: Waker = {
            let handle = handle.clone();
            let ready = ready.clone();
            Rc::new(move || {
                if !ready.replace(true) {
                    handle.wake()
                }
            })
        };
        let journal = Journal::memory(link.endpoint());
        let transfer = link.transfer();
        let mut step = pump(
            link,
            transfer.clone(),
            Store::default(),
            journal,
            signal.clone(),
            SIDEBAR_REFRESH_EVERY,
        )?;
        let (tx, rx) = mpsc::channel();
        let mut deadline = None;
        let poll = Box::new(move |tx: &mut rune::Tx| {
            const TIMER: rune::WakeKey = rune::WakeKey::new(1);
            if !ready.replace(false) && !deadline.is_some_and(|due| Instant::now() >= due) {
                return None;
            }
            match step(&rx) {
                Ok(Some((snapshot, next))) => {
                    deadline = next;
                    match next {
                        Some(due) => {
                            tx.wake_after_key(TIMER, due.saturating_duration_since(Instant::now()))
                        }
                        None => tx.cancel_wake(TIMER),
                    }
                    Some(snapshot)
                }
                Ok(None) => None,
                Err(reason) => Some(Snapshot {
                    status: Status::Offline(reason),
                    ..Default::default()
                }),
            }
        });
        let mut manager = HostManager::default();
        manager.0.insert(
            id.clone(),
            Self {
                descriptor,
                transfer,
                handle,
                signal,
                tx,
                visible: Cell::new(true),
                poll,
            },
        );
        Ok(Model::live(manager, id))
    }

    pub(super) fn send(&self, input: Input) {
        if self.tx.send(input).is_ok() {
            (self.signal)()
        }
    }

    pub(crate) fn refresh_node(&self) {
        self.send(Input::RefreshNode)
    }

    pub(crate) fn set_visible(&self, visible: bool) {
        if self.visible.replace(visible) != visible {
            self.send(Input::Visible(visible));
        }
    }

    pub(crate) fn poll(&mut self, tx: &mut rune::Tx) -> Option<Snapshot> {
        (self.poll)(tx)
    }
}

impl HostManager {
    pub(crate) fn host_mut(&mut self, id: &HostId) -> &mut LiveHost {
        self.0.get_mut(id).unwrap()
    }
}
