// C ABI for precompiled markup: a compiled unit as bytes, and back. Compiling is most of
// what an app does before its window opens; reading a compiled unit is a small part of
// that. The Go side (precompile.go) decides whether the bytes still fit the markup.
//
// This is the one module that isn't built on slint-interpreter's public API: Slint has
// the pieces for its microcontroller viewer, and says that they may change in any
// release. They sit behind the cargo feature `precompile`, so that a Slint release that
// breaks them needn't hold up go-slint: without it, goslint_precompiled_format returns
// NULL, and apps compile their markup when they start, as they do without any of this.

use crate::{guard, guard_release, set_last_error};
use slint_interpreter::{CompilationResult, Compiler};
use std::ffi::c_char;

/// What the bytes can be read by: only a library that has this same string. It names the
/// Slint release (or commit) and, after the slash, how this module writes a unit; count
/// that one up when what `precompile` does to the settings or the bytes changes. NULL if
/// this library was built without the feature. Free with `goslint_string_free`.
#[no_mangle]
pub extern "C" fn goslint_precompiled_format() -> *mut c_char {
    guard(std::ptr::null_mut(), || {
        if cfg!(feature = "precompile") {
            crate::to_c_string(concat!(env!("SLINT_PIN"), "/1"))
        } else {
            std::ptr::null_mut()
        }
    })
}

/// Compile `.slint` source with this compiler's settings, and give back the compiled unit
/// as bytes (`*out_len` of them), to free with `goslint_bytes_free`. NULL if that fails;
/// for markup with errors, `goslint_last_error` has them, one to a line.
///
/// # Safety
/// `c` must be a valid compiler pointer; `src`/`path` valid C strings; `out_len` writable.
#[no_mangle]
pub unsafe extern "C" fn goslint_compiler_precompile(
    c: *mut Compiler,
    src: *const c_char,
    path: *const c_char,
    out_len: *mut usize,
) -> *mut u8 {
    guard(std::ptr::null_mut(), || {
        let (Some(c), Some(src), Some(path), Some(out_len)) =
            (c.as_mut(), crate::opt_str(src), crate::opt_str(path), out_len.as_mut())
        else {
            set_last_error("precompile: an argument is NULL, or not valid UTF-8");
            return std::ptr::null_mut();
        };
        match unit::write(c, src, path) {
            Ok(bytes) => {
                let bytes = bytes.into_boxed_slice();
                *out_len = bytes.len();
                Box::into_raw(bytes) as *mut u8
            }
            Err(message) => {
                set_last_error(message);
                std::ptr::null_mut()
            }
        }
    })
}

/// # Safety
/// `p` and `len` must be what one call of `goslint_compiler_precompile` gave back.
#[no_mangle]
pub unsafe extern "C" fn goslint_bytes_free(p: *mut u8, len: usize) {
    guard_release((), || {
        if !p.is_null() {
            drop(Box::from_raw(std::ptr::slice_from_raw_parts_mut(p, len)));
        }
    });
}

/// Read a unit that `goslint_compiler_precompile` wrote, in a library with the same
/// `goslint_precompiled_format`. NULL if it can't be read. The result has no diagnostics.
///
/// # Safety
/// `data` must point to `len` readable bytes.
#[no_mangle]
pub unsafe extern "C" fn goslint_result_from_precompiled(
    data: *const u8,
    len: usize,
) -> *mut CompilationResult {
    guard(std::ptr::null_mut(), || {
        if data.is_null() {
            set_last_error("read precompiled: no data");
            return std::ptr::null_mut();
        }
        match unit::read(std::slice::from_raw_parts(data, len)) {
            Ok(result) => Box::into_raw(Box::new(result)),
            Err(message) => {
                set_last_error(message);
                std::ptr::null_mut()
            }
        }
    })
}

#[cfg(feature = "precompile")]
mod unit {
    use i_slint_compiler::diagnostics::DiagnosticLevel;
    use i_slint_compiler::llr::serialize;
    use i_slint_compiler::source_path::SourcePath;
    use i_slint_core::InternalToken;
    use slint_interpreter::{CompilationResult, Compiler};

    pub fn write(c: &mut Compiler, src: &str, path: &str) -> Result<Vec<u8>, String> {
        // The settings as Compiler::build_from_source would put them together. (The
        // edition is in there already: see goslint_compiler_set_edition.)
        let mut config = c.compiler_configuration(InternalToken).clone();
        config.style = c.style().cloned();
        config.include_paths = c.include_paths().clone();
        config.library_paths = c.library_paths().clone();
        // The unit is for other computers, too: nothing of this one goes into it.
        config.const_scale_factor = None; // (SLINT_SCALE_FACTOR)
        config.debug_info = false;
        if config.style.as_deref().unwrap_or("native") == "native" {
            return Err("precompile: the native style is a different one on each system; choose a style (fluent, for example)".into());
        }
        let (diagnostics, compiled) = spin_on::spin_on(serialize::compile(
            &SourcePath::new(path),
            src.to_string(),
            config,
        ));
        let Some((unit, _)) = compiled else {
            let errors: Vec<_> = diagnostics
                .iter()
                .filter(|d| d.level() == DiagnosticLevel::Error)
                .map(|d| d.to_string())
                .collect();
            return Err(errors.join("\n"));
        };
        serialize::to_bytes(&unit).map_err(|e| format!("precompile: {e}"))
    }

    pub fn read(bytes: &[u8]) -> Result<CompilationResult, String> {
        let unit = serialize::from_bytes(bytes).map_err(|e| format!("read precompiled: {e}"))?;
        Ok(CompilationResult::from_compilation_unit(unit, [], InternalToken))
    }
}

#[cfg(not(feature = "precompile"))]
mod unit {
    use slint_interpreter::{CompilationResult, Compiler};

    const WITHOUT: &str = "this libgoslint was built without precompiled markup";

    pub fn write(_: &mut Compiler, _: &str, _: &str) -> Result<Vec<u8>, String> {
        Err(WITHOUT.into())
    }
    pub fn read(_: &[u8]) -> Result<CompilationResult, String> {
        Err(WITHOUT.into())
    }
}
