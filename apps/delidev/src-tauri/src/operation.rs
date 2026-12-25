// SPDX-License-Identifier: Apache-2.0

//! The only log event of the service connections feature.

use std::time::Instant;

use uuid::Uuid;

use crate::{error::CommandError, service::ServiceId};

/// What a command does, as the stable `operation` field of the log event.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Operation {
    VaultStatus,
    VaultReset,
    ConnectionList,
    ConnectionCreate,
    ConnectionUpdate,
    ConnectionDelete,
    SignInStart,
    SignInOpen,
    SignInWait,
    IssueOrganizationsList,
    IssuesList,
    IssueRead,
    IssueLatestEventRead,
    IssueResolve,
    IssueIgnore,
    GrafanaAlertsList,
    GrafanaDashboardsList,
    GrafanaDashboardRead,
    GrafanaSilenceCreate,
    CloudflareAccountsList,
    CloudflareZonesList,
    CloudflarePagesProjectsList,
    CloudflarePagesDeploymentsList,
    CloudflareWorkersList,
    CloudflareWorkerDeploymentsList,
    CloudflareDnsRecordsList,
    CloudflareDnsRecordCreate,
    CloudflareDnsRecordUpdate,
    CloudflareDnsRecordDelete,
    CloudflareCachePurge,
    PosthogOrganizationsList,
    PosthogProjectsList,
    PosthogInsightsList,
    PosthogInsightRead,
    PosthogDashboardsList,
    PosthogDashboardRead,
    SupabaseProjectsList,
    SupabaseProjectHealthRead,
    SearchConsoleSitesList,
    SearchConsolePerformanceRead,
    SearchConsoleSitemapsList,
    FirebaseProjectsList,
    FirebaseAppsList,
}

/// Writes one event for a finished operation.
///
/// The parameters are the complete content of the event. They have no place for
/// a credential, a URL, a display name or data from a service.
pub fn log_result<T>(
    operation: Operation,
    service_id: Option<ServiceId>,
    connection_id: Option<Uuid>,
    started: Instant,
    result: &Result<T, CommandError>,
) {
    let service_id = service_id.map(ServiceId::as_str);
    let connection_id = connection_id.map(tracing::field::display);
    let duration_ms = started.elapsed().as_millis() as u64;

    match result {
        Ok(_) => {
            tracing::info!(
                ?operation,
                service_id,
                connection_id,
                duration_ms,
                "finished"
            );
        }
        Err(error) => {
            let failure = error.code;
            tracing::warn!(
                ?operation,
                service_id,
                connection_id,
                duration_ms,
                ?failure,
                "failed"
            );
        }
    }
}
