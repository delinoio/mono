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
    IssueProjectsList,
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
    CloudflareAlertTypesList,
    PosthogOrganizationsList,
    PosthogProjectsList,
    PosthogInsightsList,
    PosthogInsightRead,
    PosthogDashboardsList,
    PosthogDashboardRead,
    PosthogAlertsList,
    SupabaseProjectsList,
    SupabaseProjectHealthRead,
    SearchConsoleSitesList,
    SearchConsolePerformanceRead,
    SearchConsoleSitemapsList,
    FirebaseProjectsList,
    FirebaseAppsList,
    RelayRead,
    RelayUpdate,
    /// Brings the device and its subscriptions at the relay up to date.
    RelaySync,
    /// One stream of events from the relay.
    RelayWatch,
    NotificationsList,
    NotificationsEnable,
    NotificationsDisable,
    NotificationsDelete,
    NotificationRegister,
    NotificationUnregister,
    NotificationUrlRead,
    NotificationTextsSet,
    /// Shows the notification of one event.
    NotificationShow,
    /// Reads a service because the relay asked for it.
    NotificationCheck,
    SyncSignInStart,
    SyncSignInWait,
    SyncSetUp,
    SyncUnlock,
    SyncRun,
    SyncTurnOff,
    SyncCopyDelete,
    LinkOpen,
    /// One usage event or error report.
    TelemetrySend,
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

#[cfg(test)]
pub mod testing {
    use std::{
        io,
        sync::{Arc, Mutex},
    };

    #[derive(Clone, Default)]
    struct Captured(Arc<Mutex<Vec<u8>>>);

    impl io::Write for Captured {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0.lock().unwrap().extend_from_slice(bytes);
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    /// Returns the events of the app that `work` writes on this thread.
    pub fn capture_logs(work: impl FnOnce()) -> String {
        let logs = Captured::default();
        let writer = logs.clone();
        let subscriber = tracing_subscriber::fmt()
            .with_max_level(tracing::Level::TRACE)
            .with_ansi(false)
            .with_writer(move || writer.clone())
            .finish();

        // While only one subscriber exists, `tracing` asks the subscriber of
        // the thread that reaches an event first and keeps the answer. That can
        // be the thread of another test, which has none. A second one prevents
        // it.
        let _second = tracing::Dispatch::new(tracing::subscriber::NoSubscriber::default());

        tracing::subscriber::with_default(subscriber, work);

        let logs = String::from_utf8(logs.0.lock().unwrap().clone()).unwrap();
        // The network crates log through this subscriber only because it has no
        // filter of the app. `logging` tests that filter.
        logs.lines()
            .filter(|line| line.contains("delidev_lib"))
            .collect::<Vec<_>>()
            .join("\n")
    }
}
