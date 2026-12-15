fn main() {
    let app = derby_ui::app();
    if std::env::args_os().len() == 1 {
        app.color_scheme(rune::ColorScheme::Dark).run();
    } else {
        app.run();
    }
}
