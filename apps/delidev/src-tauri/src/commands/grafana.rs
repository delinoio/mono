// SPDX-License-Identifier: Apache-2.0

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    core::{Core, ServiceData, Target},
    operation::Operation,
    services::grafana::{self, Alert, Dashboard, DashboardPage, Matcher, Silence},
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: grafana::SERVICES,
    }
}

#[tauri::command]
pub async fn grafana_alerts_list(
    core: State<'_, Core>,
    connection_id: Uuid,
) -> Result<ServiceData<Vec<Alert>>> {
    let target = target(Operation::GrafanaAlertsList, connection_id);
    core.read(target, json!([]), grafana::alerts).await
}

#[tauri::command]
pub async fn grafana_dashboards_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    query: Option<String>,
    page: Option<u32>,
) -> Result<ServiceData<DashboardPage>> {
    let target = target(Operation::GrafanaDashboardsList, connection_id);
    core.read(target, json!([query, page]), |session| {
        grafana::dashboards(session, query, page)
    })
    .await
}

#[tauri::command]
pub async fn grafana_dashboard_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    uid: String,
) -> Result<ServiceData<Dashboard>> {
    let target = target(Operation::GrafanaDashboardRead, connection_id);
    core.read(target, json!([uid]), |session| {
        grafana::dashboard(session, uid)
    })
    .await
}

#[tauri::command]
pub async fn grafana_silence_create(
    core: State<'_, Core>,
    connection_id: Uuid,
    matchers: Vec<Matcher>,
    duration_ms: u64,
    comment: String,
) -> Result<Silence> {
    let target = target(Operation::GrafanaSilenceCreate, connection_id);
    core.change(target, |session| {
        grafana::create_silence(session, matchers, duration_ms, comment)
    })
    .await
}
