// SPDX-License-Identifier: Apache-2.0
use base64::{Engine, engine::general_purpose::STANDARD};
use tauri::AppHandle;
use tauri_plugin_notification::NotificationExt;

#[tauri::command]
pub fn lino_notify(app: AppHandle, title: String, body: String) -> Result<(), &'static str> {
    app.notification()
        .builder()
        .title(title)
        .body(body)
        .show()
        .map_err(|_| "unavailable")
}

fn suggested_name(name: &str) -> &str {
    if name.trim().is_empty()
        || name.starts_with('.')
        || name.contains(['/', '\\', ':'])
        || name.chars().any(char::is_control)
        || name.len() > 240
    {
        "attachment"
    } else {
        name
    }
}

#[tauri::command]
pub async fn lino_save_file(
    app: AppHandle,
    name: String,
    content: String,
) -> Result<bool, &'static str> {
    if content.len() > 23 * 1024 * 1024 {
        return Err("invalid_request");
    }
    let bytes = STANDARD.decode(content).map_err(|_| "invalid_request")?;
    #[cfg(target_os = "linux")]
    return save_linux(app, suggested_name(&name).to_owned(), bytes).await;

    #[cfg(not(target_os = "linux"))]
    {
        let _ = app;
        let Some(file) = rfd::AsyncFileDialog::new()
            .set_file_name(suggested_name(&name))
            .save_file()
            .await
        else {
            return Ok(false);
        };
        file.write(&bytes).await.map_err(|_| "unavailable")?;
        Ok(true)
    }
}

#[cfg(target_os = "linux")]
async fn save_linux(app: AppHandle, name: String, bytes: Vec<u8>) -> Result<bool, &'static str> {
    use gtk4::{
        DialogError, FileDialog, Window,
        gio::{Cancellable, prelude::FileExt},
    };
    use tauri::Manager;
    let (tx, rx) = tokio::sync::oneshot::channel();
    app.run_on_main_thread(move || {
        if !gtk4::is_initialized_main_thread() {
            tracing::warn!("lino_save_gtk_uninitialized");
            let _ = tx.send(Err("unavailable"));
            return;
        }
        let dialog = FileDialog::builder().modal(true).initial_name(name).build();
        dialog.save(Window::NONE, Cancellable::NONE, move |result| {
            let outcome = match result {
                Ok(file) => file.path().map(Some).ok_or("unavailable"),
                Err(error)
                    if error.matches(DialogError::Dismissed)
                        || error.matches(DialogError::Cancelled) =>
                {
                    Ok(None)
                }
                Err(error) => {
                    tracing::warn!(code = error.code(), "lino_save_dialog_failed");
                    Err("unavailable")
                }
            };
            let _ = tx.send(outcome);
        });
    })
    .map_err(|_| "unavailable")?;
    let Some(path) = rx.await.map_err(|_| "unavailable")?? else {
        return Ok(false);
    };
    tokio::task::spawn_blocking(move || std::fs::write(path, bytes))
        .await
        .map_err(|_| "unavailable")?
        .map_err(|error| {
            tracing::warn!(kind = ?error.kind(), "lino_save_write_failed");
            "unavailable"
        })?;
    Ok(true)
}

#[cfg(test)]
mod tests {
    #[test]
    fn untrusted_names_do_not_supply_paths() {
        for name in [
            "../x",
            "/tmp/document",
            "C:\\path",
            "foo:bar",
            "hidden\nfile",
            "..",
            "",
        ] {
            assert_eq!(super::suggested_name(name), "attachment");
        }
        assert_eq!(super::suggested_name("Receipt.pdf"), "Receipt.pdf");
    }
}
