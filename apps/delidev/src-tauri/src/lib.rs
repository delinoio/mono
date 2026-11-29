// SPDX-License-Identifier: Apache-2.0

//! DeliDev app shell shared by the desktop and mobile targets.
//!
//! Desktop targets (Linux, macOS and Windows) run on the Chromium Embedded
//! Framework through `tauri-runtime-cef`. Android and iOS run on the system
//! webview through `tauri-runtime-wry`, because CEF has no mobile port. The
//! `desktop` and `mobile` cfg aliases come from `tauri-build`.

mod app_info;
mod logging;

use app_info::AppInfo;

/// Returns the build and runtime details that the frontend shows.
#[tauri::command]
fn app_info() -> AppInfo {
    AppInfo::current()
}

/// Starts the app.
///
/// On desktop, a CEF process with a `--type=` switch runs as a helper.
/// Helper processes return before the app starts logging or builds a window.
#[cfg_attr(mobile, tauri::mobile_entry_point)]
#[cfg_attr(
    all(desktop, not(target_os = "linux")),
    tauri_runtime_cef::cef_entry_point
)]
pub fn run() {
    #[cfg(target_os = "linux")]
    if is_cef_helper_process(std::env::args_os()) {
        tauri_runtime_cef::run_cef_helper_process();
        return;
    }

    logging::init();
    let info = AppInfo::current();
    tracing::info!(
        version = info.version,
        runtime = ?info.runtime,
        platform = ?info.platform,
        os = info.os,
        "starting delidev"
    );

    runtime_builder()
        .invoke_handler(tauri::generate_handler![app_info])
        .run(tauri::generate_context!())
        .expect("error while running the delidev app");
}

/// Selects the CEF runtime on desktop targets.
#[cfg(desktop)]
fn runtime_builder() -> tauri::Builder<tauri::DynRuntime> {
    tauri::Builder::default().runtime(tauri_runtime_cef::Cef::default())
}

/// Selects the system webview runtime on mobile targets.
#[cfg(mobile)]
fn runtime_builder() -> tauri::Builder<tauri::DynRuntime> {
    tauri::Builder::default().runtime(tauri_runtime_wry::Wry::default())
}

// The pinned CEF entry macro reads Unicode strings. Keep this Linux dispatch
// until the macro recognizes switches in native arguments.
#[cfg(target_os = "linux")]
fn is_cef_helper_process(args: impl IntoIterator<Item = std::ffi::OsString>) -> bool {
    use std::os::unix::ffi::OsStrExt;

    args.into_iter()
        .skip(1)
        .any(|arg| arg.as_bytes().starts_with(b"--type="))
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use std::{ffi::OsString, os::unix::ffi::OsStringExt};

    use super::is_cef_helper_process;

    #[test]
    fn dispatches_cef_processes_with_native_linux_arguments() {
        let argv0 = OsString::from_vec(b"./delidev-\xff".to_vec());
        let native_argument = OsString::from_vec(b"argument-\xfe".to_vec());

        assert!(!is_cef_helper_process([
            argv0.clone(),
            native_argument.clone()
        ]));
        assert!(is_cef_helper_process([
            argv0,
            native_argument,
            OsString::from("--type=renderer"),
        ]));
        assert!(!is_cef_helper_process([OsString::from("--type=renderer")]));
    }
}
