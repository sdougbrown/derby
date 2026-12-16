//! iOS static library entry point for Derby's embedded Rune view.

/// Returns a +1 retained `RuneView *` (`UIView *`) hosting Derby. Call on the
/// UIKit main thread; Swift takes ownership with `takeRetainedValue()`.
#[cfg(target_os = "ios")]
#[allow(unsafe_code)]
#[unsafe(no_mangle)]
pub extern "C" fn derby_create_view() -> *mut std::ffi::c_void {
    derby_ui::create_ios_view()
}

#[cfg(not(target_os = "ios"))]
const _: () = {
    let _ = derby_ui::app;
};
