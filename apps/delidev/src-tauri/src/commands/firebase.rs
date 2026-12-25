// SPDX-License-Identifier: Apache-2.0

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    core::{Core, ServiceData, Target},
    operation::Operation,
    services::firebase::{self, App, Project, TokenPage},
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: firebase::SERVICES,
    }
}

#[tauri::command]
pub async fn firebase_projects_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    page_token: Option<String>,
) -> Result<ServiceData<TokenPage<Project>>> {
    let target = target(Operation::FirebaseProjectsList, connection_id);
    core.read(target, json!([page_token]), |session| {
        firebase::projects(session, page_token)
    })
    .await
}

#[tauri::command]
pub async fn firebase_apps_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    project_id: String,
    page_token: Option<String>,
) -> Result<ServiceData<TokenPage<App>>> {
    let target = target(Operation::FirebaseAppsList, connection_id);
    core.read(target, json!([project_id, page_token]), |session| {
        firebase::apps(session, project_id, page_token)
    })
    .await
}
