#[cfg(target_arch = "wasm32")]
fn main() {}

#[cfg(not(target_arch = "wasm32"))]
fn main() {
    let scene = std::env::args_os().len() > 1;
    if !scene {
        let _ = rune::set_app_icon(derby_ui::ICON);
    }
    let app = derby_ui::app();
    let handle = app.handle();
    // Rune scene captures must not depend on (or save to) the desktop profile.
    let app = if scene {
        app
    } else {
        app.init(move || derby_ui::launch::boot(move || handle.wake()))
    };
    app.run();
}
