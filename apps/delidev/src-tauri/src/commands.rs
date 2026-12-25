// SPDX-License-Identifier: Apache-2.0

//! Tauri commands of the service connections feature. The service connections
//! contract documents their names, arguments, results and errors.

use std::time::Instant;

use tauri::State;
use uuid::Uuid;

use crate::{
    connections::{Connection, ConnectionChanges, Connections, NewConnection},
    error::{CommandError, ErrorCode},
    operation::{Operation, log_result},
    service::{self, ServiceId, ServiceInfo},
    vault::VaultState,
};

/// Runs `work` on a thread that may block, and logs its result.
async fn run<T: Send + 'static>(
    connections: &Connections,
    operation: Operation,
    service_id: Option<ServiceId>,
    connection_id: Option<Uuid>,
    work: impl FnOnce(&Connections) -> Result<T, CommandError> + Send + 'static,
) -> Result<T, CommandError> {
    let started = Instant::now();
    let connections = connections.clone();
    let result = tauri::async_runtime::spawn_blocking(move || work(&connections))
        .await
        .unwrap_or_else(|_| Err(ErrorCode::Internal.into()));
    log_result(operation, service_id, connection_id, started, &result);
    result
}

#[tauri::command]
pub fn services_list() -> Vec<ServiceInfo> {
    service::catalog()
}

#[tauri::command]
pub async fn vault_status(connections: State<'_, Connections>) -> Result<VaultState, CommandError> {
    run(&connections, Operation::VaultStatus, None, None, |core| {
        Ok(core.vault().state())
    })
    .await
}

#[tauri::command]
pub async fn vault_reset(connections: State<'_, Connections>) -> Result<(), CommandError> {
    run(&connections, Operation::VaultReset, None, None, |core| {
        Ok(core.vault().reset()?)
    })
    .await
}

#[tauri::command]
pub async fn connections_list(
    connections: State<'_, Connections>,
) -> Result<Vec<Connection>, CommandError> {
    run(
        &connections,
        Operation::ConnectionList,
        None,
        None,
        |core| core.list(),
    )
    .await
}

#[tauri::command]
pub async fn connection_create(
    connections: State<'_, Connections>,
    input: NewConnection,
) -> Result<Connection, CommandError> {
    run(
        &connections,
        Operation::ConnectionCreate,
        Some(input.service_id),
        None,
        |core| core.create(input),
    )
    .await
}

#[tauri::command]
pub async fn connection_update(
    connections: State<'_, Connections>,
    connection_id: Uuid,
    changes: ConnectionChanges,
) -> Result<Connection, CommandError> {
    run(
        &connections,
        Operation::ConnectionUpdate,
        None,
        Some(connection_id),
        move |core| core.update(connection_id, changes),
    )
    .await
}

#[tauri::command]
pub async fn connection_delete(
    connections: State<'_, Connections>,
    connection_id: Uuid,
) -> Result<Connection, CommandError> {
    run(
        &connections,
        Operation::ConnectionDelete,
        None,
        Some(connection_id),
        move |core| core.delete(connection_id),
    )
    .await
}

#[cfg(test)]
mod tests {
    use std::{
        io,
        sync::{Arc, Mutex},
    };

    use super::*;
    use crate::vault::{Vault, key_store::testing::MemoryKeyStore, testing::TestDirectory};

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

    #[test]
    fn logs_name_the_connection_and_hide_user_data() {
        let directory = TestDirectory::new();
        let vault = Vault::new(directory.0.clone(), Arc::new(MemoryKeyStore::default()));
        let connections = Connections::new(Arc::new(vault));
        let logs = Captured::default();
        let writer = logs.clone();
        let subscriber = tracing_subscriber::fmt()
            .with_max_level(tracing::Level::TRACE)
            .with_ansi(false)
            .with_writer(move || writer.clone())
            .finish();
        let input: NewConnection = serde_json::from_value(serde_json::json!({
            "serviceId": "grafana",
            "displayName": "private-name",
            "server": { "type": "url", "url": "https://private-host.test" },
            "credential": { "type": "token", "token": "private-token" },
        }))
        .unwrap();
        let missing = Uuid::now_v7();

        tracing::subscriber::with_default(subscriber, || {
            tauri::async_runtime::block_on(async {
                run(
                    &connections,
                    Operation::ConnectionCreate,
                    Some(input.service_id),
                    None,
                    |core| core.create(input),
                )
                .await
                .unwrap();
                run(
                    &connections,
                    Operation::ConnectionDelete,
                    None,
                    Some(missing),
                    move |core| core.delete(missing),
                )
                .await
                .unwrap_err();
            });
        });

        let logs = String::from_utf8(logs.0.lock().unwrap().clone()).unwrap();
        assert!(logs.contains("operation=ConnectionCreate"), "{logs}");
        assert!(logs.contains("service_id=\"grafana\""), "{logs}");
        assert!(logs.contains(&format!("connection_id={missing}")), "{logs}");
        assert!(logs.contains("failure=ConnectionNotFound"), "{logs}");
        assert!(!logs.contains("private"), "{logs}");
    }
}
