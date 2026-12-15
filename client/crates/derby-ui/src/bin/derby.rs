fn main() {
    let app = derby_ui::app();
    #[cfg(not(target_arch = "wasm32"))]
    let handle = app.handle();
    // Rune scene captures must not depend on (or save to) the desktop profile.
    let app = match std::env::args_os().len() {
        1 => app.init(move || {
            let state = derby_ui::AppearanceStore::user()
                .map(derby_ui::State::with_store)
                .unwrap_or_default();
            #[cfg(not(target_arch = "wasm32"))]
            if let Ok(endpoint) = std::env::var("DERBY_ENDPOINT") {
                use derby_ui::live::*;
                let mut state = state;
                use sha2::{Digest, Sha256};
                let id = HostId::new(
                    std::env::var("DERBY_HOST_ID")
                        .unwrap_or_else(|_| format!("{:x}", Sha256::digest(endpoint.as_bytes()))),
                )
                .expect("invalid DERBY_HOST_ID");
                let host = HostDescriptor {
                    id: id.clone(),
                    kind: if endpoint.starts_with("unix:") {
                        HostKind::Local
                    } else {
                        HostKind::Remote
                    },
                    name: id.to_string(),
                    endpoint,
                    identity: None,
                };
                let mut manager = HostManager::default();
                manager.connect(
                    host,
                    state_root().expect("host state directory"),
                    move || handle.wake(),
                );
                state.model = derby_ui::model::Model::live(manager, id);
                return state;
            }
            state
        }),
        _ => app,
    };
    app.run();
}
