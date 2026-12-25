// SPDX-License-Identifier: Apache-2.0

use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    connections::ServerInput,
    relay::{ConnectionNotifications, EventSource, NotificationTexts, Relay, RelayInfo},
};

#[tauri::command]
pub async fn relay_read(relay: State<'_, Relay>) -> Result<RelayInfo> {
    relay.info().await
}

#[tauri::command]
pub async fn relay_update(
    relay: State<'_, Relay>,
    server: Option<ServerInput>,
) -> Result<RelayInfo> {
    relay.select(server).await
}

#[tauri::command]
pub async fn notifications_list(relay: State<'_, Relay>) -> Result<Vec<ConnectionNotifications>> {
    relay.list().await
}

#[tauri::command]
pub async fn notifications_enable(
    relay: State<'_, Relay>,
    connection_id: Uuid,
    event_source: EventSource,
) -> Result<ConnectionNotifications> {
    relay.enable(connection_id, event_source).await
}

#[tauri::command]
pub async fn notifications_disable(
    relay: State<'_, Relay>,
    connection_id: Uuid,
) -> Result<ConnectionNotifications> {
    relay.disable(connection_id).await
}

#[tauri::command]
pub async fn notifications_delete(
    relay: State<'_, Relay>,
    connection_id: Uuid,
    connection_name: String,
) -> Result<()> {
    relay.delete(connection_id, connection_name).await
}

#[tauri::command]
pub async fn notification_texts_set(
    relay: State<'_, Relay>,
    texts: NotificationTexts,
) -> Result<()> {
    relay.set_texts(texts).await
}
