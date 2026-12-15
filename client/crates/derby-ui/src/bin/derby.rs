#[cfg(target_arch = "wasm32")]
fn main() {}

#[cfg(not(target_arch = "wasm32"))]
fn main() {
    let app = derby_ui::app();
    let handle = app.handle();
    // Rune scene captures must not depend on (or save to) the desktop profile.
    let app = match std::env::args_os().len() {
        1 => app.init(move || derby_ui::launch::boot(move || handle.wake())),
        _ => app,
    };
    app.run();
}
