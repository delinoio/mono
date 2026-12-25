// SPDX-License-Identifier: Apache-2.0

use tauri::State;
use uuid::Uuid;

use super::Result;
use crate::{
    secret::Secret,
    sign_in::SignIn,
    sync::{SettingsSync, SyncStatus},
};

#[tauri::command]
pub async fn sync_read(sync: State<'_, SettingsSync>) -> Result<SyncStatus> {
    sync.read().await
}

/// Prepares the Google sign-in. `sign_in_open` and `sign_in_cancel` also work
/// for it.
#[tauri::command]
pub async fn sync_sign_in_start(sync: State<'_, SettingsSync>) -> Result<SignIn> {
    sync.start_sign_in().await
}

#[tauri::command]
pub async fn sync_sign_in_wait(
    sync: State<'_, SettingsSync>,
    sign_in_id: Uuid,
    completed_text: String,
) -> Result<SyncStatus> {
    sync.finish_sign_in(sign_in_id, completed_text).await
}

#[tauri::command]
pub async fn sync_set_up(sync: State<'_, SettingsSync>, passphrase: Secret) -> Result<SyncStatus> {
    sync.set_up(passphrase).await
}

#[tauri::command]
pub async fn sync_unlock(sync: State<'_, SettingsSync>, passphrase: Secret) -> Result<SyncStatus> {
    sync.unlock(passphrase).await
}

#[tauri::command]
pub async fn sync_run(sync: State<'_, SettingsSync>) -> Result<SyncStatus> {
    sync.sync().await
}

#[tauri::command]
pub async fn sync_turn_off(sync: State<'_, SettingsSync>) -> Result<SyncStatus> {
    sync.turn_off().await
}

#[tauri::command]
pub async fn sync_copy_delete(
    sync: State<'_, SettingsSync>,
    account: String,
) -> Result<SyncStatus> {
    sync.delete_copy(account).await
}
