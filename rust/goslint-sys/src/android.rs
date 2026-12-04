// Android entry point. The android-activity crate (native-activity) generates
// `ANativeActivity_onCreate`, which the framework NativeActivity calls; it then
// invokes `android_main` on a dedicated thread. We install Slint's Android
// platform, then dlopen the Go side and run its entry.
//
// Two libraries ship in the APK:
//   * libgoslint.so   — this Rust cdylib (the NativeActivity lib), exports
//                        ANativeActivity_onCreate + the goslint_* C ABI.
//   * libgoslintapp.so — the Go app, built as a c-shared, exports
//                        goslint_android_main and dynamically links goslint_*.
//
// We load the Go lib at runtime (dlopen) rather than at link time, which avoids a
// circular build dependency between the two libraries. Go's cgo resolves goslint_*
// from this already-loaded library via a NEEDED entry.

use std::cell::{Cell, RefCell};
use std::ffi::{CStr, CString};
use std::os::raw::{c_char, c_int, c_void};
use std::rc::Rc;
use std::sync::atomic::{AtomicPtr, Ordering};

use i_slint_backend_android_activity::AndroidPlatform;
use i_slint_core::api::PlatformError;
use i_slint_core::platform::{Clipboard, EventLoopProxy, Platform, WindowAdapter};
use i_slint_core::{InternalToken, SlintContextWeak};
use std::time::Duration;

extern "C" {
    fn dlopen(filename: *const c_char, flag: c_int) -> *mut c_void;
    fn dlsym(handle: *mut c_void, symbol: *const c_char) -> *mut c_void;
    fn dlerror() -> *mut c_char;
}

#[link(name = "log")]
extern "C" {
    fn __android_log_write(prio: c_int, tag: *const c_char, text: *const c_char) -> c_int;
}

const RTLD_NOW: c_int = 2;
const ANDROID_LOG_INFO: c_int = 4;
const ANDROID_LOG_ERROR: c_int = 6;

// alog writes to logcat under the "goslint" tag — the ONLY diagnostic channel an
// Android app has. Every failure path in android_main must log here: a silent
// bail is a black screen with nothing to debug (watch with `adb logcat -s goslint`).
fn alog(prio: c_int, msg: &str) {
    if let Ok(c) = CString::new(msg) {
        unsafe { __android_log_write(prio, c"goslint".as_ptr(), c.as_ptr()) };
    }
}

// dlerror_str returns the pending dlopen/dlsym error, consuming it.
fn dlerror_str() -> String {
    unsafe {
        let e = dlerror();
        if e.is_null() {
            "unknown (dlerror returned no message)".into()
        } else {
            CStr::from_ptr(e).to_string_lossy().into_owned()
        }
    }
}

// The process JavaVM and the NativeActivity jobject, captured on every
// android_main entry (activity recreation runs android_main again with a fresh
// AndroidApp, so these are re-stored, not set-once). Exposed to Go so apps can
// reach platform APIs over JNI (Bluetooth, notifications, ...) — the JVM already
// lives in every Android app process; this just hands Go the two pointers JNI
// needs. The activity reference is owned by the framework: never delete it.
static JAVA_VM: AtomicPtr<c_void> = AtomicPtr::new(std::ptr::null_mut());
static ACTIVITY: AtomicPtr<c_void> = AtomicPtr::new(std::ptr::null_mut());

/// The process `JavaVM*` for JNI interop, or NULL before android_main has run.
#[no_mangle]
pub extern "C" fn goslint_android_java_vm() -> *mut c_void {
    JAVA_VM.load(Ordering::Acquire)
}

/// The NativeActivity `jobject` (a JNI reference owned by the framework — do NOT
/// delete it), or NULL before android_main has run and after its activity is
/// destroyed (the framework deletes the reference then).
#[no_mangle]
pub extern "C" fn goslint_android_activity() -> *mut c_void {
    ACTIVITY.load(Ordering::Acquire)
}

// Slint's AndroidPlatform, in a slot android_main empties when its activity ends.
//
// Slint keeps the platform in a thread-local SlintContext, and the platform's one
// window holds a strong handle back to that context, so the thread-local's
// destructor frees neither. Every recreated activity would keep its window, Skia
// renderer and the Java helper that pins the Activity. Emptying the slot breaks the
// cycle. Every Platform method is forwarded (see UPDATING.md).
struct ReleasablePlatform {
    slot: Rc<RefCell<Option<AndroidPlatform>>>,
    // The clock stops here once the platform is gone, so time never runs backwards.
    last_time: Cell<Duration>,
}

impl ReleasablePlatform {
    fn with<R>(&self, gone: R, f: impl FnOnce(&AndroidPlatform) -> R) -> R {
        self.slot.borrow().as_ref().map_or(gone, f)
    }
}

const PLATFORM_RELEASED: &str = "the Android platform was released: its activity is destroyed";

impl Platform for ReleasablePlatform {
    fn create_window_adapter(&self) -> Result<Rc<dyn WindowAdapter>, PlatformError> {
        self.with(Err(PLATFORM_RELEASED.into()), |p| p.create_window_adapter())
    }
    fn run_event_loop(&self) -> Result<(), PlatformError> {
        self.with(Err(PLATFORM_RELEASED.into()), |p| p.run_event_loop())
    }
    fn process_events(
        &self,
        timeout: Option<Duration>,
        token: InternalToken,
    ) -> Result<std::ops::ControlFlow<()>, PlatformError> {
        self.with(Err(PLATFORM_RELEASED.into()), |p| {
            p.process_events(timeout, token)
        })
    }
    fn bind_context(&self, ctx: SlintContextWeak, token: InternalToken) {
        self.with((), |p| p.bind_context(ctx, token))
    }
    #[allow(deprecated)]
    fn set_event_loop_quit_on_last_window_closed(&self, quit: bool) {
        self.with((), |p| p.set_event_loop_quit_on_last_window_closed(quit))
    }
    fn new_event_loop_proxy(&self) -> Option<Box<dyn EventLoopProxy>> {
        self.with(None, |p| p.new_event_loop_proxy())
    }
    fn duration_since_start(&self) -> Duration {
        let t = self.with(self.last_time.get(), |p| p.duration_since_start());
        self.last_time.set(t);
        t
    }
    fn click_interval(&self) -> Duration {
        self.with(Duration::ZERO, |p| p.click_interval())
    }
    fn cursor_flash_cycle(&self) -> Duration {
        self.with(Duration::ZERO, |p| p.cursor_flash_cycle())
    }
    fn set_clipboard_text(&self, text: &str, clipboard: Clipboard) {
        self.with((), |p| p.set_clipboard_text(text, clipboard))
    }
    fn clipboard_text(&self, clipboard: Clipboard) -> Option<String> {
        self.with(None, |p| p.clipboard_text(clipboard))
    }
    fn debug_log(&self, arguments: std::fmt::Arguments) {
        match self.slot.borrow().as_ref() {
            Some(p) => p.debug_log(arguments),
            None => alog(ANDROID_LOG_INFO, &arguments.to_string()),
        }
    }
    fn open_url(&self, url: &str) -> Result<(), PlatformError> {
        self.with(Err(PLATFORM_RELEASED.into()), |p| p.open_url(url))
    }
    fn long_press_interval(&self, token: InternalToken) -> Duration {
        self.with(Duration::ZERO, |p| p.long_press_interval(token))
    }
}

// release_platform drops the activity's platform once the app's entry returned.
// A window still shown holds its component, and the component its window, so
// hide it first.
fn release_platform(slot: &RefCell<Option<AndroidPlatform>>) {
    let Some(platform) = slot.borrow_mut().take() else { return };
    if let Ok(adapter) = platform.create_window_adapter() {
        let _ = adapter.window().hide();
    }
    drop(platform);
}

#[no_mangle]
pub extern "C" fn android_main(app: i_slint_backend_android_activity::AndroidApp) {
    // catch_unwind (not `guard`): a panic must not cross the android-activity / JNI
    // boundary, and on Android the only diagnostic anyone can read is logcat —
    // guard's last-error slot has no reader here.
    let r = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
        // Android apps have no writable /tmp; capture the app's private data dir so the
        // Go side can extract embedded .slint assets there. Pass it as an explicit
        // argument (env vars don't reach Go's already-captured environ reliably).
        let data_dir = app
            .internal_data_path()
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or_default();

        // Capture the JNI pointers before `app` moves into the platform. Stored
        // (not once-set): android_main reruns on activity recreation.
        JAVA_VM.store(app.vm_as_ptr(), Ordering::Release);
        ACTIVITY.store(app.activity_as_ptr(), Ordering::Release);

        let platform = Rc::new(RefCell::new(Some(AndroidPlatform::new(app))));
        if let Err(e) =
            i_slint_core::platform::set_platform(Box::new(ReleasablePlatform {
                slot: platform.clone(),
                last_time: Cell::default(),
            }))
        {
            alog(
                ANDROID_LOG_ERROR,
                &format!("set_platform failed: {e:?} (AlreadySet = the activity was recreated in a live process)"),
            );
            return;
        }

        unsafe {
            let lib = CString::new("libgoslintapp.so").unwrap();
            let handle = dlopen(lib.as_ptr(), RTLD_NOW);
            if handle.is_null() {
                alog(
                    ANDROID_LOG_ERROR,
                    &format!("dlopen(libgoslintapp.so) failed: {} — the Go app library is missing or unloadable", dlerror_str()),
                );
                return;
            }
            let name = CString::new("goslint_android_main").unwrap();
            let entry = dlsym(handle, name.as_ptr());
            if entry.is_null() {
                alog(
                    ANDROID_LOG_ERROR,
                    &format!("dlsym(goslint_android_main) failed: {} — the Go library doesn't export the entry point", dlerror_str()),
                );
                return;
            }
            let entry: extern "C" fn(*const c_char) = std::mem::transmute(entry);
            // unwrap_or_default: a data dir with an interior NUL would otherwise panic
            // across the JNI boundary; an empty c_dir is a benign fallback.
            let c_dir = CString::new(data_dir).unwrap_or_default();
            alog(ANDROID_LOG_INFO, "handing off to goslint_android_main");
            entry(c_dir.as_ptr()); // blocks running the event loop; c_dir outlives it
        }
        ACTIVITY.store(std::ptr::null_mut(), Ordering::Release);
        release_platform(&platform);
        alog(ANDROID_LOG_INFO, "goslint_android_main returned; activity platform released");
    }));
    if r.is_err() {
        alog(ANDROID_LOG_ERROR, "panic in android_main — the app cannot start");
    }
}
