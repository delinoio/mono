// SPDX-License-Identifier: Apache-2.0

use tauri::{AppHandle, State};
use tauri_plugin_opener::OpenerExt;
use uuid::Uuid;

use super::Result;
use crate::{
    connections::Connection,
    core::Core,
    error::ErrorCode,
    operation::Operation,
    sign_in::{SignIn, SignInInput},
};

#[tauri::command]
pub async fn sign_in_start(core: State<'_, Core>, input: SignInInput) -> Result<SignIn> {
    core.start_sign_in(input).await
}

/// Opens the page of the service in the system browser.
#[tauri::command]
pub async fn sign_in_open(app: AppHandle, core: State<'_, Core>, sign_in_id: Uuid) -> Result<()> {
    core.local(Operation::SignInOpen, None, None, move |core| {
        let page = core.sign_ins().page(sign_in_id)?;
        app.opener()
            .open_url(page, None::<&str>)
            .map_err(|_| ErrorCode::BrowserUnavailable.into())
    })
    .await
}

#[tauri::command]
pub async fn sign_in_wait(
    core: State<'_, Core>,
    sign_in_id: Uuid,
    completed_text: String,
) -> Result<Connection> {
    core.finish_sign_in(sign_in_id, completed_text).await
}

#[tauri::command]
pub fn sign_in_cancel(core: State<'_, Core>, sign_in_id: Uuid) {
    core.sign_ins().cancel(sign_in_id);
}
