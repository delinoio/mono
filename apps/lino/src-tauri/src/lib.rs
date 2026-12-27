// SPDX-License-Identifier: Apache-2.0
#![cfg(any(target_os = "macos", windows, target_os = "ios", target_os = "android"))]

mod auth;
#[cfg(desktop)]
mod desktop;
#[cfg(desktop)]
pub use desktop::run;

#[cfg(mobile)]
#[tauri::mobile_entry_point]
pub fn run() {
    use tauri::Manager;

    tracing_subscriber::fmt()
        .with_max_level(tracing::Level::INFO)
        .init();
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .plugin(
            tauri_plugin_opener::Builder::new()
                .open_js_links_on_click(false)
                .build(),
        )
        .setup(|app| {
            app.manage(auth::Auth::new()?);
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            auth::lino_status,
            auth::lino_sign_in,
            auth::lino_sign_out,
            auth::lino_rpc,
            auth::lino_open
        ])
        .run(tauri::generate_context!())
        .expect("cannot run Lino");
}
