// SPDX-License-Identifier: Apache-2.0

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    core::{Core, ServiceData, Target},
    operation::Operation,
    services::{
        Page,
        posthog::{
            self, Alert, Dashboard, DashboardSummary, Insight, InsightSummary, Organization,
            Project,
        },
    },
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: posthog::SERVICES,
    }
}

#[tauri::command]
pub async fn posthog_organizations_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    page: Option<u32>,
) -> Result<ServiceData<Page<Organization>>> {
    let target = target(Operation::PosthogOrganizationsList, connection_id);
    core.read(target, json!([page]), |session| {
        posthog::organizations(session, page)
    })
    .await
}

#[tauri::command]
pub async fn posthog_projects_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization_id: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<Project>>> {
    let target = target(Operation::PosthogProjectsList, connection_id);
    core.read(target, json!([organization_id, page]), |session| {
        posthog::projects(session, organization_id, page)
    })
    .await
}

#[tauri::command]
pub async fn posthog_insights_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    search: Option<String>,
    page: Option<u32>,
) -> Result<ServiceData<Page<InsightSummary>>> {
    let target = target(Operation::PosthogInsightsList, connection_id);
    core.read(target, json!([project_id, search, page]), |session| {
        posthog::insights(session, project_id, search, page)
    })
    .await
}

#[tauri::command]
pub async fn posthog_insight_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    insight_id: String,
) -> Result<ServiceData<Insight>> {
    let target = target(Operation::PosthogInsightRead, connection_id);
    core.read(target, json!([project_id, insight_id]), |session| {
        posthog::insight(session, project_id, insight_id)
    })
    .await
}

#[tauri::command]
pub async fn posthog_dashboards_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    search: Option<String>,
    page: Option<u32>,
) -> Result<ServiceData<Page<DashboardSummary>>> {
    let target = target(Operation::PosthogDashboardsList, connection_id);
    core.read(target, json!([project_id, search, page]), |session| {
        posthog::dashboards(session, project_id, search, page)
    })
    .await
}

#[tauri::command]
pub async fn posthog_dashboard_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    dashboard_id: String,
) -> Result<ServiceData<Dashboard>> {
    let target = target(Operation::PosthogDashboardRead, connection_id);
    core.read(target, json!([project_id, dashboard_id]), |session| {
        posthog::dashboard(session, project_id, dashboard_id)
    })
    .await
}

#[tauri::command]
pub async fn posthog_alerts_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<Alert>>> {
    let target = target(Operation::PosthogAlertsList, connection_id);
    core.read(target, json!([project_id, page]), |session| {
        posthog::alerts(session, project_id, page)
    })
    .await
}
