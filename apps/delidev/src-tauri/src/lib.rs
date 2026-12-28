// SPDX-License-Identifier: Apache-2.0

//! DeliDev app shell shared by the desktop and mobile targets.
//!
//! Desktop targets (Linux, macOS and Windows) run on the Chromium Embedded
//! Framework through `tauri-runtime-cef`. Android and iOS run on the system
//! webview through `tauri-runtime-wry`, because CEF has no mobile port. The
//! `desktop` and `mobile` cfg aliases come from `tauri-build`.

mod app_info;
#[cfg(desktop)]
mod byoa;
mod commands;
mod error;
mod files;
mod http;
#[cfg(target_os = "linux")]
mod launch;
mod logging;
mod operation;
mod sand;
mod secret;
mod telemetry;
#[cfg(desktop)]
mod updater;

use app_info::AppInfo;
use http::{HttpClient, Limits};
#[cfg(target_os = "linux")]
pub use launch::restart_with_utf8_argv0;
use tauri::Manager;
use telemetry::{Destinations, Telemetry};

/// Returns the build and runtime details that the frontend shows.
#[tauri::command]
fn app_info() -> AppInfo {
    AppInfo::current()
}

/// Starts the app.
///
/// On desktop, `cef_entry_point` handles the CEF helper processes first: CEF
/// relaunches this executable as its renderer, GPU, network and utility
/// processes with a `--type=` switch, and the attribute makes those processes
/// run the helper and return before the Tauri app is built.
#[cfg_attr(mobile, tauri::mobile_entry_point)]
#[cfg_attr(desktop, tauri_runtime_cef::cef_entry_point)]
pub fn run() {
    logging::init();
    let info = AppInfo::current();
    tracing::info!(
        version = info.version,
        runtime = ?info.runtime,
        platform = ?info.platform,
        os = info.os,
        "starting delidev"
    );

    let app = runtime_builder()
        .plugin(
            // The app opens only web pages, and only from Rust.
            tauri_plugin_opener::Builder::new()
                .open_js_links_on_click(false)
                .build(),
        )
        .setup(|app| {
            let data = app.path().app_data_dir()?;
            let http = HttpClient::new(Limits::default());
            let telemetry = Telemetry::new(
                data.clone(),
                http.as_ref().ok().cloned(),
                Destinations::from_build(),
            );
            telemetry.install_panic_hook();
            app.manage(telemetry);
            app.manage(sand::Sand::new(http));
            #[cfg(desktop)]
            {
                app.manage(byoa::AllowedDirs::new(data));
                updater::start(app.handle())?;
            }
            Ok(())
        })
        .invoke_handler(invoke_handler())
        .build(tauri::generate_context!())
        .expect("error while building the delidev app");
    app.run(|_app, _event| {
        #[cfg(mobile)]
        if let tauri::RunEvent::Opened { urls, .. } = _event {
            let auth = _app.state::<sand::Sand>();
            for url in urls {
                auth.login.opened(url);
            }
        }
        #[cfg(desktop)]
        if matches!(_event, tauri::RunEvent::Exit) {
            updater::install_on_exit(_app);
        }
    });
}

/// Selects the CEF runtime on desktop targets and adds the plugin for `byoa`,
/// which mobile targets cannot start.
#[cfg(desktop)]
fn runtime_builder() -> tauri::Builder<tauri::DynRuntime> {
    tauri::Builder::default()
        .runtime(tauri_runtime_cef::Cef::default())
        .plugin(byoa::plugin())
}

/// Selects the system webview runtime on mobile targets.
#[cfg(mobile)]
fn runtime_builder() -> tauri::Builder<tauri::DynRuntime> {
    tauri::Builder::default().runtime(tauri_runtime_wry::Wry::default())
}

#[cfg(desktop)]
fn invoke_handler() -> impl Fn(tauri::ipc::Invoke<tauri::DynRuntime>) -> bool + Send + Sync + 'static
{
    tauri::generate_handler![
        app_info,
        sand::sand_status,
        sand::sand_sign_in,
        sand::sand_sign_out,
        sand::sand_console,
        sand::sand_open_external,
        sand::sand_rpc,
        byoa::byoa_dirs_read,
        byoa::byoa_dirs_add,
        byoa::byoa_dirs_remove,
        byoa::byoa_open_login_url,
        commands::telemetry::telemetry_read,
        commands::telemetry::telemetry_update,
        commands::telemetry::telemetry_record,
        commands::telemetry::telemetry_report,
    ]
}

#[cfg(mobile)]
fn invoke_handler() -> impl Fn(tauri::ipc::Invoke<tauri::DynRuntime>) -> bool + Send + Sync + 'static
{
    tauri::generate_handler![
        app_info,
        sand::sand_status,
        sand::sand_sign_in,
        sand::sand_sign_out,
        sand::sand_console,
        sand::sand_open_external,
        sand::sand_rpc,
        commands::telemetry::telemetry_read,
        commands::telemetry::telemetry_update,
        commands::telemetry::telemetry_record,
        commands::telemetry::telemetry_report,
    ]
}
