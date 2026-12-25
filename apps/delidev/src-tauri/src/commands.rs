// SPDX-License-Identifier: Apache-2.0

//! Tauri commands of the service connections feature. The service connections
//! contract documents their names, arguments, results and errors.

pub mod cloudflare;
pub mod firebase;
pub mod grafana;
pub mod posthog;
pub mod search_console;
pub mod sign_in;
pub mod supabase;

use serde_json::json;
use tauri::State;
use uuid::Uuid;

use crate::{
    connections::{Connection, ConnectionChanges, NewConnection},
    core::{Core, ServiceData, Target},
    error::CommandError,
    operation::Operation,
    service::{self, ServiceInfo},
    services::issues::{self, Issue, IssueChange, IssueEvent, IssuePage, OrganizationPage},
    vault::VaultState,
};

type Result<T> = std::result::Result<T, CommandError>;

#[tauri::command]
pub fn services_list(core: State<'_, Core>) -> Vec<ServiceInfo> {
    service::catalog(core.oauth())
}

#[tauri::command]
pub async fn vault_status(core: State<'_, Core>) -> Result<VaultState> {
    core.local(Operation::VaultStatus, None, None, |core| {
        Ok(core.connections().vault().state())
    })
    .await
}

#[tauri::command]
pub async fn vault_reset(core: State<'_, Core>) -> Result<()> {
    core.local(Operation::VaultReset, None, None, Core::reset_vault)
        .await
}

#[tauri::command]
pub async fn connections_list(core: State<'_, Core>) -> Result<Vec<Connection>> {
    core.local(Operation::ConnectionList, None, None, |core| {
        core.connections().list()
    })
    .await
}

#[tauri::command]
pub async fn connection_create(core: State<'_, Core>, input: NewConnection) -> Result<Connection> {
    let service_id = Some(input.service_id);
    core.local(Operation::ConnectionCreate, service_id, None, |core| {
        core.connections().create(input)
    })
    .await
}

#[tauri::command]
pub async fn connection_update(
    core: State<'_, Core>,
    connection_id: Uuid,
    changes: ConnectionChanges,
) -> Result<Connection> {
    core.local(
        Operation::ConnectionUpdate,
        None,
        Some(connection_id),
        move |core| core.update_connection(connection_id, changes),
    )
    .await
}

#[tauri::command]
pub async fn connection_delete(core: State<'_, Core>, connection_id: Uuid) -> Result<Connection> {
    core.local(
        Operation::ConnectionDelete,
        None,
        Some(connection_id),
        move |core| core.delete_connection(connection_id),
    )
    .await
}

fn issue_target(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: issues::SERVICES,
    }
}

#[tauri::command]
pub async fn issue_organizations_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    cursor: Option<String>,
) -> Result<ServiceData<OrganizationPage>> {
    let target = issue_target(Operation::IssueOrganizationsList, connection_id);
    core.read(target, json!([cursor]), |session| {
        issues::organizations(session, cursor)
    })
    .await
}

#[tauri::command]
pub async fn issues_list(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization: String,
    query: Option<String>,
    cursor: Option<String>,
) -> Result<ServiceData<IssuePage>> {
    let target = issue_target(Operation::IssuesList, connection_id);
    let key = json!([organization, query, cursor]);
    core.read(target, key, |session| {
        issues::list(session, organization, query, cursor)
    })
    .await
}

#[tauri::command]
pub async fn issue_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization: String,
    issue_id: String,
) -> Result<ServiceData<Issue>> {
    let target = issue_target(Operation::IssueRead, connection_id);
    let key = json!([organization, issue_id]);
    core.read(target, key, |session| {
        issues::read(session, organization, issue_id)
    })
    .await
}

#[tauri::command]
pub async fn issue_latest_event_read(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization: String,
    issue_id: String,
) -> Result<ServiceData<IssueEvent>> {
    let target = issue_target(Operation::IssueLatestEventRead, connection_id);
    let key = json!([organization, issue_id]);
    core.read(target, key, |session| {
        issues::latest_event(session, organization, issue_id)
    })
    .await
}

#[tauri::command]
pub async fn issue_resolve(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization: String,
    issue_id: String,
    issue_name: String,
) -> Result<Issue> {
    let target = issue_target(Operation::IssueResolve, connection_id);
    core.change(target, |session| {
        issues::change(
            session,
            organization,
            issue_id,
            issue_name,
            IssueChange::Resolve,
        )
    })
    .await
}

#[tauri::command]
pub async fn issue_ignore(
    core: State<'_, Core>,
    connection_id: Uuid,
    organization: String,
    issue_id: String,
    issue_name: String,
) -> Result<Issue> {
    let target = issue_target(Operation::IssueIgnore, connection_id);
    core.change(target, |session| {
        issues::change(
            session,
            organization,
            issue_id,
            issue_name,
            IssueChange::Ignore,
        )
    })
    .await
}

#[cfg(test)]
mod tests {
    use std::{
        io,
        sync::{Arc, Mutex},
    };

    use super::*;
    use crate::{
        core::testing::TestCore,
        http::testing::{Fixture, respond},
        service::ServiceId,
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

    /// Every private value contains the word `secret`.
    #[test]
    fn logs_name_the_connection_and_hide_user_data() {
        let fixture = Fixture::new(vec![respond(500, &["X-Header: secret"], "secret-body")]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        let id = test.connection_id;
        let logs = Captured::default();
        let writer = logs.clone();
        let subscriber = tracing_subscriber::fmt()
            .with_max_level(tracing::Level::TRACE)
            .with_ansi(false)
            .with_writer(move || writer.clone())
            .finish();
        let changes = serde_json::from_value(json!({ "displayName": "secret-name" })).unwrap();
        let missing = Uuid::now_v7();

        // While only one subscriber exists, `tracing` asks the subscriber of
        // the thread that reaches an event first and keeps the answer. That can
        // be the thread of another test, which has none. A second one prevents
        // it.
        let _second = tracing::Dispatch::new(tracing::subscriber::NoSubscriber::default());

        tracing::subscriber::with_default(subscriber, || {
            tauri::async_runtime::block_on(async {
                let core = &test.core;
                core.local(Operation::ConnectionUpdate, None, Some(id), move |core| {
                    core.update_connection(id, changes)
                })
                .await
                .unwrap();
                core.local(
                    Operation::ConnectionDelete,
                    None,
                    Some(missing),
                    move |core| core.delete_connection(missing),
                )
                .await
                .unwrap_err();
                let target = issue_target(Operation::IssuesList, id);
                core.read(target, json!(["secret-key"]), |session| {
                    issues::list(session, "secret-org".into(), Some("secret".into()), None)
                })
                .await
                .unwrap();
            });
        });

        assert_eq!(fixture.received().len(), 1);
        let logs = String::from_utf8(logs.0.lock().unwrap().clone()).unwrap();
        // The network crates log through this subscriber only because it has no
        // filter of the app. `logging` tests that filter.
        let logs: String = logs
            .lines()
            .filter(|line| line.contains("delidev_lib"))
            .collect::<Vec<_>>()
            .join("\n");
        assert!(logs.contains("operation=ConnectionUpdate"), "{logs}");
        assert!(logs.contains("operation=IssuesList"), "{logs}");
        assert!(logs.contains("service_id=\"sentry\""), "{logs}");
        assert!(logs.contains(&format!("connection_id={id}")), "{logs}");
        assert!(logs.contains("failure=ServiceFailed"), "{logs}");
        assert!(logs.contains("failure=ConnectionNotFound"), "{logs}");
        assert!(!logs.contains("secret"), "{logs}");
        assert!(!logs.contains(fixture.url.as_str()), "{logs}");
    }
}
