// SPDX-License-Identifier: Apache-2.0

use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    connections::ServerInput,
    relay::{
        ConnectionNotifications, DeletedNotifications, EventSource, NotificationTexts, Relay,
        RelayInfo, WebhookUrl,
    },
    services::registration::RegistrationTarget,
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
) -> Result<DeletedNotifications> {
    relay.delete(connection_id, connection_name).await
}

#[tauri::command]
pub async fn notification_url_read(
    relay: State<'_, Relay>,
    connection_id: Uuid,
) -> Result<WebhookUrl> {
    relay.url(connection_id).await
}

#[tauri::command]
pub async fn notification_register(
    relay: State<'_, Relay>,
    connection_id: Uuid,
    target: RegistrationTarget,
    resource_name: String,
) -> Result<ConnectionNotifications> {
    relay.register(connection_id, target, resource_name).await
}

#[tauri::command]
pub async fn notification_unregister(
    relay: State<'_, Relay>,
    connection_id: Uuid,
    registration_id: Uuid,
    registration_name: String,
) -> Result<ConnectionNotifications> {
    relay
        .unregister(connection_id, registration_id, registration_name)
        .await
}

#[tauri::command]
pub async fn notification_texts_set(
    relay: State<'_, Relay>,
    texts: NotificationTexts,
) -> Result<()> {
    relay.set_texts(texts).await
}
