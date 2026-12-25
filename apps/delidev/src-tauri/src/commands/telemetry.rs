// SPDX-License-Identifier: Apache-2.0

use tauri::State;

use super::Result;
use crate::telemetry::{Choices, FrontendError, Telemetry, TelemetryStatus, UsageEvent};

#[tauri::command]
pub async fn telemetry_read(telemetry: State<'_, Telemetry>) -> Result<TelemetryStatus> {
    Ok(telemetry.status())
}

#[tauri::command]
pub async fn telemetry_update(
    telemetry: State<'_, Telemetry>,
    choices: Choices,
) -> Result<TelemetryStatus> {
    telemetry.update(choices)
}

/// Returns before the event arrives, because nothing depends on it.
#[tauri::command]
pub async fn telemetry_record(telemetry: State<'_, Telemetry>, event: UsageEvent) -> Result<()> {
    let telemetry = telemetry.inner().clone();
    tauri::async_runtime::spawn(async move { telemetry.record(event).await });
    Ok(())
}

#[tauri::command]
pub async fn telemetry_report(telemetry: State<'_, Telemetry>, error: FrontendError) -> Result<()> {
    telemetry.report(error).await
}
