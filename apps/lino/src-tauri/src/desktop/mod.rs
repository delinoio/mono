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

use tauri::{AppHandle, Emitter, Manager, WindowEvent};
use tray_icon::{
    Icon, TrayIcon, TrayIconBuilder,
    menu::{Menu, MenuItem},
};

#[tauri::command]
async fn ownsand(
    state: tauri::State<'_, service::Management>,
    action: service::Action,
    organization_id: Option<String>,
    token: Option<String>,
    confirmation: Option<String>,
) -> Result<service::Status, &'static str> {
    let result = service::manage(
        &state,
        action,
        organization_id.as_deref().unwrap_or_default(),
        token,
        confirmation,
    )
    .await;
    if let Err(reason) = result {
        tracing::warn!(?action, reason, "ownsand_failed")
    }
    result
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
        let _ = crate::rustls_provider::install_default();
        if tauri::async_runtime::block_on(service::remove_agent()).is_err() {
            std::process::exit(1);
        }
        return;
    }
    let builder = tauri::Builder::default().runtime(tauri_runtime_wry::Wry::default());
    // A second launch must exit before the remaining plugins initialize and
    // instead show the running window. Register this plugin first for that
    // reason.
    #[cfg(windows)]
    let builder = builder.plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| {
        reopen(app);
    }));
    builder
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
            crate::main_window::create(app)?;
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
            crate::files::lino_save_file,
            crate::files::lino_notify,
            lino_uninstall,
            recognize::lino_recognize,
            lino_tray,
            ownsand
        ])
        .build(crate::main_window::defer_creation(
            tauri::generate_context!(),
        ))
        .expect("cannot build Lino Desktop")
        .run(|_app, _event| {
            #[cfg(target_os = "macos")]
            if matches!(_event, tauri::RunEvent::Reopen { .. }) {
                reopen(_app)
            }
        });
}
