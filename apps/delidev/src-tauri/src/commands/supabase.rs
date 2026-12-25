// SPDX-License-Identifier: Apache-2.0

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    core::{Core, ServiceData, Target},
    operation::Operation,
    services::supabase::{self, Component, Project},
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: supabase::SERVICES,
    }
}

#[tauri::command]
pub async fn supabase_projects_list(
    core: State<'_, Core>,
    connection_id: Uuid,
) -> Result<ServiceData<Vec<Project>>> {
    let target = target(Operation::SupabaseProjectsList, connection_id);
    core.read(target, json!([]), supabase::projects).await
}

#[tauri::command]
pub async fn supabase_project_health_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
) -> Result<ServiceData<Vec<Component>>> {
    let target = target(Operation::SupabaseProjectHealthRead, connection_id);
    core.read(target, json!([project_id]), |session| {
        supabase::project_health(session, project_id)
    })
    .await
}
