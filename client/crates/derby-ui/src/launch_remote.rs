use super::{
    Launch, Page, launch, switch_host,
    view::{action, warning},
};
use crate::{Frame, State};
use derby_hosts::{HostDescriptor, HostError, HostId, Places};
use rune::{El, TextEdit, Tx, col, text};
use rune_kit_core::TextInput;
use sha2::{Digest, Sha256};

#[derive(Default)]
pub(super) struct Form {
    pub name: TextEdit,
    pub address: TextEdit,
    pub identity: TextEdit,
    pub error: Option<HostError>,
}

impl Form {
    pub fn descriptor(&self, places: &Places) -> Result<HostDescriptor, HostError> {
        let address = self.address.text.trim();
        let endpoint = if address.starts_with("wss://") {
            address.to_string()
        } else {
            let host = address.strip_prefix("https://").unwrap_or(address);
            let host = host.strip_suffix('/').unwrap_or(host);
            if host.is_empty() || host.contains(['/', '?', '#', '@', '\\']) || host.ends_with(':') {
                return Err(HostError::InvalidRemoteEndpoint);
            }
            format!("wss://{host}/ws")
        };
        let id = match places.hosts().iter().find(|h| h.endpoint == endpoint) {
            Some(host) => host.id.clone(),
            None => {
                let digest = format!("{:x}", Sha256::digest(&endpoint));
                HostId::new(format!("remote-{}", &digest[..48]))?
            }
        };
        let mut name = self.name.text.trim();
        if name.is_empty() {
            let authority = endpoint[6..].split(['/', '?']).next().unwrap_or_default();
            name = if let Some(end) = authority.find(']') {
                &authority[..=end]
            } else {
                authority.split(':').next().unwrap_or_default()
            };
            if name.is_empty() {
                return Err(HostError::InvalidRemoteEndpoint);
            }
        }
        let identity = self.identity.text.trim();
        HostDescriptor::remote(
            id,
            name.to_owned(),
            endpoint,
            (!identity.is_empty()).then(|| identity.into()),
        )
    }
}

pub(super) fn add(s: &mut State, tx: &mut Tx) {
    let l = launch(s);
    l.page = Page::Remote;
    if let Some(job) = &mut l.pending {
        job.connect = None;
    }
    tx.focus_when_shown("server-address", true);
    tx.scroll_to_instant("launch-card", 0.0, 0.0);
}

fn field(error: &HostError) -> &'static str {
    match error {
        HostError::InvalidName => "server-name",
        HostError::InvalidIdentity => "server-identity",
        _ => "server-address",
    }
}

fn submit(s: &mut State, tx: &mut Tx) {
    let l = launch(s);
    match l.form.descriptor(&l.places) {
        Ok(host) => switch_host(s, host),
        Err(e) => {
            tx.focus_when_shown(field(&e), true);
            tx.scroll_into_view(field(&e));
            l.form.error = Some(e);
        }
    }
}

pub(super) fn view(l: &Launch, f: Frame) -> El {
    let k = f.k;
    let mut form = col().w_full().gap(16.0).child(
        text("Connect to a server")
            .font(k.text(derby_theme::PROJECT))
            .color(k.c.text_base),
    );
    for (key, label, hint) in [
        (
            "server-address",
            "Server address",
            "wss://node.tailnet.ts.net/ws",
        ),
        ("server-name", "Name (optional)", "Defaults to the hostname"),
        (
            "server-identity",
            "Identity label (optional)",
            "A label, not a password",
        ),
    ] {
        let binding = match key {
            "server-name" => &l.form.name,
            "server-identity" => &l.form.identity,
            _ => &l.form.address,
        };
        let input = TextInput::new(binding)
            .label(label)
            .placeholder(hint)
            .width(None)
            .height(derby_theme::TOUCH)
            .on_edit(move |s: &mut State| {
                let form = &mut launch(s).form;
                match key {
                    "server-name" => &mut form.name,
                    "server-identity" => &mut form.identity,
                    _ => &mut form.address,
                }
            })
            .on_change(|s: &mut State, _| launch(s).form.error = None)
            .on_submit(submit)
            .build(k)
            .key(key);
        let mut row = col()
            .w_full()
            .gap(4.0)
            .child(text(label).font(k.ty.ui_medium).color(k.c.text_base))
            .child(input);
        if let Some(error) = &l.form.error
            && field(error) == key
        {
            let message = match error {
                HostError::InvalidName => "Use up to 80 characters without control characters.",
                HostError::InvalidIdentity => {
                    "Use up to 128 characters without control characters."
                }
                _ => "Enter a hostname or a wss:// address without credentials or a fragment.",
            };
            row = row.child(warning(f, message).key("server-error"));
        }
        form = form.child(row);
    }
    form.child(action(f, "server-connect", "Connect", true, submit).w_full())
}
