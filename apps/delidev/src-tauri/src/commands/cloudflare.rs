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
        cloudflare::{
            self, Account, AlertType, DnsRecord, DnsRecordIdentity, DnsRecordInput,
            PagesDeployment, PagesProject, PurgeScope, Worker, WorkerDeployment, Zone,
        },
    },
};

fn target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: cloudflare::SERVICES,
    }
}

#[tauri::command]
pub async fn cloudflare_accounts_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    page: Option<u32>,
) -> Result<ServiceData<Page<Account>>> {
    let target = target(Operation::CloudflareAccountsList, connection_id);
    core.read(target, json!([page]), |session| {
        cloudflare::accounts(session, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_zones_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    page: Option<u32>,
) -> Result<ServiceData<Page<Zone>>> {
    let target = target(Operation::CloudflareZonesList, connection_id);
    core.read(target, json!([page]), |session| {
        cloudflare::zones(session, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_pages_projects_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    account_id: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<PagesProject>>> {
    let target = target(Operation::CloudflarePagesProjectsList, connection_id);
    core.read(target, json!([account_id, page]), |session| {
        cloudflare::pages_projects(session, account_id, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_pages_deployments_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    account_id: String,
    project_name: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<PagesDeployment>>> {
    let target = target(Operation::CloudflarePagesDeploymentsList, connection_id);
    let key = json!([account_id, project_name, page]);
    core.read(target, key, |session| {
        cloudflare::pages_deployments(session, account_id, project_name, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_workers_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    account_id: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<Worker>>> {
    let target = target(Operation::CloudflareWorkersList, connection_id);
    core.read(target, json!([account_id, page]), |session| {
        cloudflare::workers(session, account_id, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_worker_deployments_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    account_id: String,
    worker_name: String,
    page: Option<u32>,
) -> Result<ServiceData<Page<WorkerDeployment>>> {
    let target = target(Operation::CloudflareWorkerDeploymentsList, connection_id);
    core.read(target, json!([account_id, worker_name, page]), |session| {
        cloudflare::worker_deployments(session, account_id, worker_name, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_dns_records_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    zone_id: String,
    search: Option<String>,
    page: Option<u32>,
) -> Result<ServiceData<Page<DnsRecord>>> {
    let target = target(Operation::CloudflareDnsRecordsList, connection_id);
    core.read(target, json!([zone_id, search, page]), |session| {
        cloudflare::dns_records(session, zone_id, search, page)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_dns_record_create(
    core: State<'_, Core>,
    connection_id: Uuid,
    zone_id: String,
    zone_name: String,
    record: DnsRecordInput,
) -> Result<DnsRecord> {
    let target = target(Operation::CloudflareDnsRecordCreate, connection_id);
    core.change(target, |session| {
        cloudflare::create_dns_record(session, zone_id, zone_name, record)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_dns_record_update(
    core: State<'_, Core>,
    connection_id: Uuid,
    zone_id: String,
    expected: DnsRecordIdentity,
    record: DnsRecordInput,
) -> Result<DnsRecord> {
    let target = target(Operation::CloudflareDnsRecordUpdate, connection_id);
    core.change(target, |session| {
        cloudflare::update_dns_record(session, zone_id, expected, record)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_dns_record_delete(
    core: State<'_, Core>,
    connection_id: Uuid,
    zone_id: String,
    expected: DnsRecordIdentity,
) -> Result<()> {
    let target = target(Operation::CloudflareDnsRecordDelete, connection_id);
    core.change(target, |session| {
        cloudflare::delete_dns_record(session, zone_id, expected)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_cache_purge(
    core: State<'_, Core>,
    connection_id: Uuid,
    zone_id: String,
    zone_name: String,
    scope: PurgeScope,
) -> Result<()> {
    let target = target(Operation::CloudflareCachePurge, connection_id);
    core.change(target, |session| {
        cloudflare::purge_cache(session, zone_id, zone_name, scope)
    })
    .await
}

#[tauri::command]
pub async fn cloudflare_alert_types_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    account_id: String,
) -> Result<ServiceData<Vec<AlertType>>> {
    let target = target(Operation::CloudflareAlertTypesList, connection_id);
    core.read(target, json!([account_id]), |session| {
        cloudflare::alert_types(session, account_id)
    })
    .await
}
