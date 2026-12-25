// SPDX-License-Identifier: Apache-2.0

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    core::{Core, ServiceData, Target},
    operation::Operation,
    services::search_console::{self, PerformanceInput, PerformanceRow, Site, Sitemap},
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: search_console::SERVICES,
    }
}

#[tauri::command]
pub async fn search_console_sites_list(
    core: State<'_, Core>,
    connection_id: Uuid,
) -> Result<ServiceData<Vec<Site>>> {
    let target = target(Operation::SearchConsoleSitesList, connection_id);
    core.read(target, json!([]), search_console::sites).await
}

#[tauri::command]
pub async fn search_console_performance_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    site_id: String,
    input: PerformanceInput,
) -> Result<ServiceData<Vec<PerformanceRow>>> {
    let target = target(Operation::SearchConsolePerformanceRead, connection_id);
    core.read(target, json!([site_id, input]), |session| {
        search_console::performance(session, site_id, input)
    })
    .await
}

#[tauri::command]
pub async fn search_console_sitemaps_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    site_id: String,
) -> Result<ServiceData<Vec<Sitemap>>> {
    let target = target(Operation::SearchConsoleSitemapsList, connection_id);
    core.read(target, json!([site_id]), |session| {
        search_console::sitemaps(session, site_id)
    })
    .await
}
