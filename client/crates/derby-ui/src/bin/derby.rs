fn main() {
    let app = derby_ui::app();
    // Rune scene captures must not depend on (or save to) the desktop profile.
    let app = match std::env::args_os().len() {
        1 => app.init(|| {
            derby_ui::AppearanceStore::user()
                .map(derby_ui::State::with_store)
                .unwrap_or_default()
        }),
        _ => app,
    };
    app.run();
}
