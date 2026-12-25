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
mod cache;
mod commands;
mod connections;
mod core;
mod error;
mod http;
mod logging;
mod notifier;
mod oauth;
mod operation;
mod relay;
mod secret;
mod service;
mod services;
mod sign_in;
mod sync;
mod telemetry;
#[cfg(desktop)]
mod updater;
mod vault;

use std::sync::Arc;

use app_info::AppInfo;
use cache::Cache;
use connections::Connections;
use http::{HttpClient, Limits};
use notifier::SystemNotifier;
use relay::{NoPushTokens, Platform, Relay, Timing};
use sync::{SettingsSync, SyncTiming};
use tauri::Manager;
use telemetry::{Destinations, Telemetry};
use vault::{Vault, key_store::SystemKeyStore, passphrase::Cost};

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
        // Only Rust shows notifications. The frontend has no permission for the
        // commands of this plugin.
        .plugin(tauri_plugin_notification::init())
        // A second `setup` replaces the first one, so this is the only one.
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
            let vault = Vault::new(data.clone(), Arc::new(SystemKeyStore));
            // The system can delete the cache directory, which is fine: the app
            // reads the data again.
            let cache = Cache::new(app.path().app_cache_dir()?.join("service-data"));
            let core = crate::core::Core::new(
                Connections::new(Arc::new(vault)),
                cache,
                http,
                crate::core::Endpoints::default(),
                oauth::OAuthConfig::from_build(),
            );
            let relay = Relay::new(
                core.clone(),
                data,
                Platform::current(),
                Arc::new(NoPushTokens),
                Arc::new(SystemNotifier(app.handle().clone())),
                Timing::default(),
            );
            app.manage(relay.clone());
            let sync = SettingsSync::new(
                core.clone(),
                relay.clone(),
                Cost::RECOMMENDED,
                SyncTiming::default(),
            );
            app.manage(core);
            app.manage(sync.clone());
            tauri::async_runtime::spawn(relay.run());
            tauri::async_runtime::spawn(sync.run());
            #[cfg(desktop)]
            updater::start(app.handle())?;
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            app_info,
            commands::services_list,
            commands::vault_status,
            commands::vault_reset,
            commands::connections_list,
            commands::connection_create,
            commands::connection_update,
            commands::connection_delete,
            commands::notifications::relay_read,
            commands::notifications::relay_update,
            commands::notifications::notifications_list,
            commands::notifications::notifications_enable,
            commands::notifications::notifications_disable,
            commands::notifications::notifications_delete,
            commands::notifications::notification_texts_set,
            commands::notifications::notification_url_read,
            commands::notifications::notification_register,
            commands::notifications::notification_unregister,
            commands::sync::sync_read,
            commands::sync::sync_sign_in_start,
            commands::sync::sync_sign_in_wait,
            commands::sync::sync_set_up,
            commands::sync::sync_unlock,
            commands::sync::sync_run,
            commands::sync::sync_turn_off,
            commands::sync::sync_copy_delete,
            commands::sign_in::sign_in_start,
            commands::sign_in::sign_in_open,
            commands::sign_in::sign_in_wait,
            commands::sign_in::sign_in_cancel,
            commands::issue_organizations_list,
            commands::issue_projects_list,
            commands::issues_list,
            commands::issue_read,
            commands::issue_latest_event_read,
            commands::issue_resolve,
            commands::issue_ignore,
            commands::grafana::grafana_alerts_list,
            commands::grafana::grafana_dashboards_list,
            commands::grafana::grafana_dashboard_read,
            commands::grafana::grafana_silence_create,
            commands::cloudflare::cloudflare_accounts_list,
            commands::cloudflare::cloudflare_zones_list,
            commands::cloudflare::cloudflare_pages_projects_list,
            commands::cloudflare::cloudflare_pages_deployments_list,
            commands::cloudflare::cloudflare_workers_list,
            commands::cloudflare::cloudflare_worker_deployments_list,
            commands::cloudflare::cloudflare_dns_records_list,
            commands::cloudflare::cloudflare_dns_record_create,
            commands::cloudflare::cloudflare_dns_record_update,
            commands::cloudflare::cloudflare_dns_record_delete,
            commands::cloudflare::cloudflare_cache_purge,
            commands::cloudflare::cloudflare_alert_types_list,
            commands::posthog::posthog_organizations_list,
            commands::posthog::posthog_projects_list,
            commands::posthog::posthog_insights_list,
            commands::posthog::posthog_insight_read,
            commands::posthog::posthog_dashboards_list,
            commands::posthog::posthog_dashboard_read,
            commands::posthog::posthog_alerts_list,
            commands::supabase::supabase_projects_list,
            commands::supabase::supabase_project_health_read,
            commands::search_console::search_console_sites_list,
            commands::search_console::search_console_performance_read,
            commands::search_console::search_console_sitemaps_list,
            commands::firebase::firebase_projects_list,
            commands::firebase::firebase_apps_list,
            commands::link::link_open,
            commands::telemetry::telemetry_read,
            commands::telemetry::telemetry_update,
            commands::telemetry::telemetry_record,
            commands::telemetry::telemetry_report,
        ])
        .build(tauri::generate_context!())
        .expect("error while building the delidev app");
    app.run(|_app, _event| {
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
