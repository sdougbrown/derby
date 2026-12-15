fn main() {
    let app = derby_ui::app();
    #[cfg(not(target_arch = "wasm32"))]
    let handle = app.handle();
    // Rune scene captures must not depend on (or save to) the desktop profile.
    let app = match std::env::args_os().len() {
        1 => app.init(move || {
            #[cfg(target_arch = "wasm32")]
            return derby_ui::AppearanceStore::user()
                .map(derby_ui::State::with_store)
                .unwrap_or_default();
            #[cfg(not(target_arch = "wasm32"))]
            derby_ui::launch::boot(move || handle.wake())
        }),
        _ => app,
    };
    app.run();
}
