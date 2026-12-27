// SPDX-License-Identifier: Apache-2.0
use crate::auth;
mod installer;
#[cfg(target_os = "macos")]
#[path = "macos.rs"]
mod platform;
#[cfg(windows)]
#[path = "windows.rs"]
mod platform;
mod recognize;
mod service;

use std::time::Duration;

use base64::{Engine, engine::general_purpose::STANDARD};
use tauri::{AppHandle, Emitter, Manager, WindowEvent};
use tauri_plugin_notification::NotificationExt;
use tray_icon::{
    Icon, TrayIcon, TrayIconBuilder,
    menu::{Menu, MenuItem},
};

#[tauri::command]
fn lino_notify(app: AppHandle, title: String, body: String) -> Result<(), &'static str> {
    app.notification()
        .builder()
        .title(title)
        .body(body)
        .show()
        .map_err(|_| "unavailable")
}

#[tauri::command]
async fn lino_uninstall(app: AppHandle) -> Result<(), &'static str> {
    tokio::task::spawn_blocking(platform::uninstall_desktop)
        .await
        .map_err(|_| "unavailable")?
        .map_err(|_| "unavailable")?;
    app.exit(0);
    Ok(())
}

fn suggested_name(name: &str) -> &str {
    if name.trim().is_empty()
        || name.starts_with('.')
        || name.contains(['/', '\\', ':'])
        || name.chars().any(char::is_control)
        || name.len() > 240
    {
        "attachment"
    } else {
        name
    }
}

#[tauri::command]
async fn lino_save_file(name: String, content: String) -> Result<bool, &'static str> {
    if content.len() > 23 * 1024 * 1024 {
        return Err("invalid_request");
    }
    let bytes = STANDARD.decode(content).map_err(|_| "invalid_request")?;
    let Some(file) = rfd::AsyncFileDialog::new()
        .set_file_name(suggested_name(&name))
        .save_file()
        .await
    else {
        return Ok(false);
    };
    file.write(&bytes).await.map_err(|_| "unavailable")?;
    Ok(true)
}

fn reopen(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.unminimize();
        let _ = window.set_focus();
    }
}

#[derive(Clone, serde::Deserialize)]
struct TrayLabels {
    open: String,
    quit: String,
    computer: String,
    ready: String,
    working: String,
    paused: String,
    offline: String,
    setup: String,
}
#[tauri::command]
fn lino_tray(state: tauri::State<'_, tokio::sync::watch::Sender<TrayLabels>>, labels: TrayLabels) {
    state.send_replace(labels);
}

struct Tray {
    icon: TrayIcon,
    show: MenuItem,
    status: MenuItem,
    quit: MenuItem,
}

// The native menu and tray handles belong to the UI thread for their lifetime.
thread_local! {
    static TRAY: std::cell::OnceCell<Tray> = const { std::cell::OnceCell::new() };
}

fn tray(app: &AppHandle) -> Result<(), Box<dyn std::error::Error>> {
    let (sender, mut receiver) = tokio::sync::watch::channel(TrayLabels {
        open: "Open".into(),
        quit: "Quit Lino".into(),
        computer: "My computer".into(),
        ready: "Ready".into(),
        working: "Working".into(),
        paused: "New work paused".into(),
        offline: "Offline".into(),
        setup: "Setup needed".into(),
    });
    app.manage(sender);
    let show = MenuItem::with_id("show", "Open Lino", true, None);
    let status = MenuItem::with_id("computer", "My computer", true, None);
    let quit = MenuItem::with_id("quit", "Quit Lino", true, None);
    let menu = Menu::with_items(&[&show, &status, &quit])?;
    let image = app.default_window_icon().ok_or("missing Lino icon")?;
    let icon = TrayIconBuilder::new()
        .with_icon(Icon::from_rgba(
            image.rgba().to_vec(),
            image.width(),
            image.height(),
        )?)
        .with_tooltip("Lino")
        .with_menu(Box::new(menu))
        .build()?;
    TRAY.with(|slot| {
        slot.set(Tray {
            icon,
            show,
            status,
            quit,
        })
    })
    .map_err(|_| "Lino tray already initialized")?;
    app.on_menu_event(|app, event| match event.id().as_ref() {
        "show" => reopen(app),
        "computer" => {
            reopen(app);
            let _ = app.emit("lino-computer", ());
        }
        "quit" => app.exit(0),
        _ => {}
    });
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        use service::TrayState::*;
        loop {
            let labels = receiver.borrow_and_update().clone();
            let state = service::tray_state(service::status().await);
            let label = match state {
                Setup => labels.setup,
                Offline => labels.offline,
                Paused => labels.paused,
                Working(n) => format!("{} ({n})", labels.working),
                Ready => labels.ready,
            };
            if app
                .run_on_main_thread(move || {
                    TRAY.with(|slot| {
                        if let Some(tray) = slot.get() {
                            tray.show.set_text(format!("{} Lino", labels.open));
                            tray.status
                                .set_text(format!("{} — {label}", labels.computer));
                            tray.quit.set_text(labels.quit);
                            let _ = tray.icon.set_tooltip(Some(format!("Lino — {label}")));
                        }
                    });
                })
                .is_err()
            {
                break;
            }
            if let Ok(Err(_)) =
                tokio::time::timeout(Duration::from_secs(10), receiver.changed()).await
            {
                break;
            }
        }
    });
    Ok(())
}

pub fn run() {
    tracing_subscriber::fmt()
        .with_max_level(tracing::Level::INFO)
        .init();
    // The NSIS hook requests the signed OwnSand uninstaller only after a
    // separate opt-in. That package checks the inventory and asks again.
    #[cfg(windows)]
    if std::env::args_os()
        .nth(1)
        .is_some_and(|arg| arg == "--review-ownsand-removal")
    {
        let _ = rustls::crypto::ring::default_provider().install_default();
        if tauri::async_runtime::block_on(installer::run(true)).is_err() || platform::installed() {
            std::process::exit(1);
        }
        return;
    }
    tauri::Builder::default()
        .runtime(tauri_runtime_wry::Wry::default())
        .plugin(
            tauri_plugin_opener::Builder::new()
                .open_js_links_on_click(false)
                .build(),
        )
        .plugin(tauri_plugin_notification::init())
        .setup(|app| {
            app.manage(auth::Auth::new()?);
            app.manage(service::Management::default());
            tray(app.handle())?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .invoke_handler(tauri::generate_handler![
            auth::lino_status,
            auth::lino_sign_in,
            auth::lino_sign_out,
            auth::lino_rpc,
            auth::lino_open,
            lino_save_file,
            lino_notify,
            lino_uninstall,
            recognize::lino_recognize,
            lino_tray,
            service::ownsand
        ])
        .build(tauri::generate_context!())
        .expect("cannot build Lino Desktop")
        .run(|_app, _event| {
            #[cfg(target_os = "macos")]
            if matches!(_event, tauri::RunEvent::Reopen { .. }) {
                reopen(_app)
            }
        });
}

#[cfg(test)]
mod tests {
    #[test]
    fn untrusted_names_do_not_supply_paths() {
        for name in [
            "../x",
            "/tmp/document",
            "C:\\path",
            "foo:bar",
            "hidden\nfile",
            "..",
            "",
        ] {
            assert_eq!(super::suggested_name(name), "attachment");
        }
        assert_eq!(super::suggested_name("Receipt.pdf"), "Receipt.pdf");
    }
}
