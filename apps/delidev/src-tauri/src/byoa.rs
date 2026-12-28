// SPDX-License-Identifier: Apache-2.0

//! Connects the frontend to the `byoa` command that ships with the app, and
//! persists user-selected project directories for the BYOA policy.
//!
//! `byoa-sidecar.mjs` builds the command and adds it to the bundles.

use std::{
    fs, io,
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
};

use serde::{Deserialize, Serialize};
use tauri::{
    AppHandle, Manager, Runtime, State, plugin::TauriPlugin, utils::platform::current_exe,
};
use tauri_plugin_byoa::Policy;
use tauri_plugin_opener::OpenerExt;
use url::Url;
use uuid::Uuid;

use crate::{
    error::{CommandError, ErrorCode, Field},
    files::{create_private_directory, lock_private_file, write_private_file},
};

type Result<T> = std::result::Result<T, CommandError>;

/// The file name of the sidecar. Keep it equal to `sidecarName` in
/// `byoa-sidecar.mjs`.
#[cfg(windows)]
const PROGRAM: &str = "delidev-byoa.exe";
#[cfg(not(windows))]
const PROGRAM: &str = "delidev-byoa";

const DIRS_FILE: &str = "byoa-dirs.json";
const DIRS_LOCK: &str = "byoa-dirs.lock";
const MAX_ALLOWED_DIRS: usize = 32;

#[derive(Default, Serialize, Deserialize)]
struct StoredDirs {
    directories: Vec<String>,
}

/// Manages the local directories that the user explicitly permitted for BYOA
/// coding agent runs on desktop.
#[derive(Clone)]
pub struct AllowedDirs(Arc<AllowedDirsInner>);

struct AllowedDirsInner {
    data_dir: PathBuf,
    guard: Mutex<()>,
}

impl AllowedDirs {
    pub fn new(data_dir: PathBuf) -> Self {
        Self(Arc::new(AllowedDirsInner {
            data_dir,
            guard: Mutex::new(()),
        }))
    }

    pub fn list(&self) -> Vec<String> {
        let _guard = self.0.guard.lock().unwrap_or_else(|e| e.into_inner());
        read_stored(&self.0.data_dir)
    }

    pub fn add(&self, raw_path: &str) -> Result<Vec<String>> {
        let trimmed = raw_path.trim();
        if trimmed.is_empty() {
            return Err(CommandError::invalid(Field::Resource));
        }
        let candidate = Path::new(trimmed);
        if !candidate.is_absolute() {
            return Err(CommandError::invalid(Field::Resource));
        }
        let canonical =
            fs::canonicalize(candidate).map_err(|_| CommandError::invalid(Field::Resource))?;
        if !canonical.is_dir() {
            return Err(CommandError::invalid(Field::Resource));
        }
        let normalized = canonical.to_string_lossy().into_owned();

        let _guard = self.0.guard.lock().unwrap_or_else(|e| e.into_inner());
        let _lock = lock_private_file(&self.0.data_dir, DIRS_LOCK)
            .map_err(|_| CommandError::from(ErrorCode::StorageFailed))?;
        let mut dirs = read_stored(&self.0.data_dir);
        if !dirs.iter().any(|entry| entry == &normalized) {
            if dirs.len() >= MAX_ALLOWED_DIRS {
                return Err(CommandError::invalid(Field::Resource));
            }
            dirs.push(normalized);
            write_stored(&self.0.data_dir, &dirs)?;
        }
        Ok(dirs)
    }

    pub fn remove(&self, raw_path: &str) -> Result<Vec<String>> {
        let target = raw_path.trim();
        let _guard = self.0.guard.lock().unwrap_or_else(|e| e.into_inner());
        let _lock = lock_private_file(&self.0.data_dir, DIRS_LOCK)
            .map_err(|_| CommandError::from(ErrorCode::StorageFailed))?;
        let mut dirs = read_stored(&self.0.data_dir);
        let original_len = dirs.len();
        dirs.retain(|entry| entry != target);
        if dirs.len() != original_len {
            write_stored(&self.0.data_dir, &dirs)?;
        }
        Ok(dirs)
    }
}

fn read_stored(data_dir: &Path) -> Vec<String> {
    let path = data_dir.join(DIRS_FILE);
    let Ok(bytes) = fs::read(path) else {
        return Vec::new();
    };
    let Ok(parsed) = serde_json::from_slice::<StoredDirs>(&bytes) else {
        return Vec::new();
    };
    parsed.directories
}

fn write_stored(data_dir: &Path, directories: &[String]) -> Result<()> {
    let bytes = serde_json::to_vec(&StoredDirs {
        directories: directories.to_vec(),
    })
    .map_err(|_| CommandError::from(ErrorCode::Internal))?;
    if let Err(error) = write_stored_atomic(data_dir, &bytes) {
        tracing::warn!(kind = ?error.kind(), "byoa_dirs_not_stored");
        return Err(CommandError::from(ErrorCode::StorageFailed));
    }
    Ok(())
}

fn write_stored_atomic(data_dir: &Path, bytes: &[u8]) -> io::Result<()> {
    create_private_directory(data_dir)?;
    let temporary = data_dir.join(format!(".{DIRS_FILE}.{}.tmp", Uuid::now_v7()));
    let written = write_private_file(&temporary, bytes).and_then(|file| {
        // Windows does not rename an open file.
        drop(file);
        fs::rename(&temporary, data_dir.join(DIRS_FILE))
    });
    if written.is_err() {
        let _ = fs::remove_file(&temporary);
    }
    written
}

/// Returns the plugin that starts the sidecar. Each new connection reads the
/// user-approved directories from `AllowedDirs` and forwards existing ones to
/// the `byoa` policy.
pub fn plugin<R: Runtime>() -> TauriPlugin<R> {
    tauri_plugin_byoa::init(|app| {
        // The plugin rejects a relative path. Without a known location of the
        // app it therefore reports a missing command and never starts another
        // `byoa` from `PATH`.
        let command = current_exe().map_or_else(|_| PROGRAM.into(), |exe| sidecar(&exe));
        let mut policy = Policy::new().command_path(command);
        if let Some(store) = app.try_state::<AllowedDirs>() {
            for dir in store.list() {
                let path = PathBuf::from(dir);
                if path.is_dir() {
                    policy = policy.allow_directory(path);
                }
            }
        }
        policy
    })
}

#[tauri::command]
pub fn byoa_dirs_read(dirs: State<'_, AllowedDirs>) -> Vec<String> {
    dirs.list()
}

/// Opens the native OS folder picker so only a directory explicitly chosen by
/// the user is added to the BYOA policy. The webview cannot supply a path.
#[tauri::command]
pub async fn byoa_dirs_add(app: AppHandle, dirs: State<'_, AllowedDirs>) -> Result<Vec<String>> {
    let picked = pick_directory(&app).await?;
    let dirs = dirs.inner().clone();
    tauri::async_runtime::spawn_blocking(move || add_picked_directory(&dirs, picked))
        .await
        .map_err(|_| CommandError::from(ErrorCode::Internal))?
}

#[tauri::command]
pub fn byoa_dirs_remove(dirs: State<'_, AllowedDirs>, path: String) -> Result<Vec<String>> {
    dirs.remove(&path)
}

/// Validates a BYOA vendor login URL before opening it in the system browser.
/// Only HTTPS URLs with a host and no embedded credentials are accepted.
fn verify_login_url(raw: &str) -> Result<Url> {
    let url = Url::parse(raw).map_err(|_| CommandError::invalid(Field::Resource))?;
    if url.scheme() != "https"
        || url.host().is_none()
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return Err(CommandError::invalid(Field::Resource));
    }
    Ok(url)
}

/// Opens a verified HTTPS BYOA agent login URL in the system browser.
#[tauri::command]
pub fn byoa_open_login_url(app: AppHandle, url: String) -> Result<()> {
    let verified = verify_login_url(&url)?;
    app.opener()
        .open_url(verified, None::<&str>)
        .map_err(|_| CommandError::from(ErrorCode::BrowserUnavailable))
}

fn add_picked_directory(dirs: &AllowedDirs, picked: Option<PathBuf>) -> Result<Vec<String>> {
    let Some(path) = picked else {
        return Ok(dirs.list());
    };
    let Some(path) = path.to_str() else {
        return Err(CommandError::invalid(Field::Resource));
    };
    dirs.add(path)
}

#[cfg(any(target_os = "macos", windows))]
async fn pick_directory<R: Runtime>(_app: &AppHandle<R>) -> Result<Option<PathBuf>> {
    Ok(rfd::AsyncFileDialog::new()
        .pick_folder()
        .await
        .map(|handle| handle.path().to_path_buf()))
}

#[cfg(target_os = "linux")]
async fn pick_directory<R: Runtime>(app: &AppHandle<R>) -> Result<Option<PathBuf>> {
    use gtk4::{
        DialogError, FileDialog, Window,
        gio::{Cancellable, prelude::FileExt},
    };

    let (tx, rx) = tokio::sync::oneshot::channel();
    app.run_on_main_thread(move || {
        if !gtk4::is_initialized_main_thread() {
            tracing::warn!("byoa_folder_picker_gtk_uninitialized");
            let _ = tx.send(Err(CommandError::from(ErrorCode::Internal)));
            return;
        }
        let dialog = FileDialog::builder().modal(true).build();
        dialog.select_folder(Window::NONE, Cancellable::NONE, move |result| {
            let outcome = match result {
                Ok(file) => Ok(file.path()),
                Err(error)
                    if error.matches(DialogError::Dismissed)
                        || error.matches(DialogError::Cancelled) =>
                {
                    Ok(None)
                }
                Err(error) => {
                    tracing::warn!(
                        domain = %error.domain().as_str(),
                        code = error.code(),
                        "byoa_folder_picker_failed"
                    );
                    Err(CommandError::from(ErrorCode::Internal))
                }
            };
            let _ = tx.send(outcome);
        });
    })
    .map_err(|_| {
        tracing::warn!("byoa_folder_picker_dispatch_failed");
        CommandError::from(ErrorCode::Internal)
    })?;

    rx.await.map_err(|_| {
        tracing::warn!("byoa_folder_picker_channel_closed");
        CommandError::from(ErrorCode::Internal)
    })?
}

#[cfg(not(any(target_os = "macos", windows, target_os = "linux")))]
async fn pick_directory<R: Runtime>(_app: &AppHandle<R>) -> Result<Option<PathBuf>> {
    tracing::warn!("byoa_folder_picker_unsupported_platform");
    Err(CommandError::from(ErrorCode::Internal))
}

/// Finds the sidecar of the app executable `app`.
fn sidecar(app: &Path) -> PathBuf {
    let beside = app.with_file_name(PROGRAM);
    // Debian and RPM packages with CEF move the app executable from `/usr/bin`
    // to `/usr/share/DeliDev`, next to `libcef.so`, but not the sidecar. Only
    // an app in a `share/DeliDev` directory has this layout. Elsewhere, the
    // third ancestor is an unrelated directory, such as `/` for
    // `/opt/DeliDev/delidev`. Remove this when the Tauri bundler keeps both in
    // one directory.
    if cfg!(target_os = "linux")
        && !beside.is_file()
        && app
            .parent()
            .is_some_and(|directory| directory.ends_with("share/DeliDev"))
        && let Some(prefix) = app.ancestors().nth(3)
    {
        let packaged = prefix.join("bin").join(PROGRAM);
        if packaged.is_file() {
            return packaged;
        }
    }
    beside
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;

    /// An installation prefix that is removed at the end of the test.
    struct Prefix(PathBuf);

    impl Prefix {
        fn new(name: &str) -> Self {
            let path =
                std::env::temp_dir().join(format!("delidev-byoa-{name}-{}", std::process::id()));
            let _ = fs::remove_dir_all(&path);
            fs::create_dir_all(path.join("bin")).unwrap();
            fs::create_dir_all(path.join("share/DeliDev")).unwrap();
            Self(path)
        }
    }

    impl Drop for Prefix {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    #[test]
    fn sidecar_is_beside_the_app() {
        let prefix = Prefix::new("beside");
        let app = prefix.0.join("share/DeliDev/delidev");
        let beside = prefix.0.join("share/DeliDev").join(PROGRAM);

        // A missing sidecar also gives this path, so that the plugin reports
        // it.
        assert_eq!(sidecar(&app), beside);

        fs::write(&beside, "").unwrap();
        fs::write(prefix.0.join("bin").join(PROGRAM), "").unwrap();
        assert_eq!(sidecar(&app), beside);
    }

    #[test]
    fn allowed_dirs_validates_persists_and_removes() {
        let prefix = Prefix::new("dirs");
        let data_dir = prefix.0.join("data");
        let project = prefix.0.join("project");
        fs::create_dir_all(&project).unwrap();
        let file = prefix.0.join("not-a-dir.txt");
        fs::write(&file, "x").unwrap();

        let store = AllowedDirs::new(data_dir.clone());
        assert!(store.list().is_empty());

        // Reject relative, missing, and non-directory paths.
        assert_eq!(
            store.add("relative/path").unwrap_err().code,
            ErrorCode::InvalidArgument
        );
        assert_eq!(
            store
                .add(&prefix.0.join("missing").to_string_lossy())
                .unwrap_err()
                .code,
            ErrorCode::InvalidArgument
        );
        assert_eq!(
            store.add(&file.to_string_lossy()).unwrap_err().code,
            ErrorCode::InvalidArgument
        );

        let canonical = fs::canonicalize(&project)
            .unwrap()
            .to_string_lossy()
            .into_owned();
        let after_add = store.add(&project.to_string_lossy()).unwrap();
        assert_eq!(after_add, vec![canonical.clone()]);

        // Adding the same directory again is idempotent.
        assert_eq!(
            store.add(&project.to_string_lossy()).unwrap(),
            vec![canonical.clone()]
        );

        // A new store instance reads the persisted directory list.
        let reloaded = AllowedDirs::new(data_dir);
        assert_eq!(reloaded.list(), vec![canonical.clone()]);

        assert!(reloaded.remove(&canonical).unwrap().is_empty());
        assert!(reloaded.list().is_empty());
    }

    #[test]
    fn write_stored_replaces_atomically_and_cleans_up_temp_files() {
        let prefix = Prefix::new("atomic");
        let data_dir = prefix.0.join("data");
        let first = vec!["/first".to_owned()];
        let second = vec!["/first".to_owned(), "/second".to_owned()];

        write_stored(&data_dir, &first).unwrap();
        assert_eq!(read_stored(&data_dir), first);

        write_stored(&data_dir, &second).unwrap();
        assert_eq!(read_stored(&data_dir), second);

        let leftover_temps = |dir: &Path| {
            fs::read_dir(dir)
                .unwrap()
                .filter_map(|entry| entry.ok())
                .filter(|entry| entry.file_name().to_string_lossy().ends_with(".tmp"))
                .count()
        };
        assert_eq!(leftover_temps(&data_dir), 0);

        // Replacing the target with a directory forces `fs::rename` to fail;
        // the temporary file must be removed and `StorageFailed` returned.
        let target = data_dir.join(DIRS_FILE);
        fs::remove_file(&target).unwrap();
        fs::create_dir(&target).unwrap();
        assert_eq!(
            write_stored(&data_dir, &first).unwrap_err().code,
            ErrorCode::StorageFailed
        );
        assert_eq!(leftover_temps(&data_dir), 0);
    }

    #[test]
    fn add_picked_directory_handles_cancel_and_selection() {
        let prefix = Prefix::new("picked");
        let data_dir = prefix.0.join("data");
        let project = prefix.0.join("project");
        fs::create_dir_all(&project).unwrap();
        let file = prefix.0.join("file.txt");
        fs::write(&file, "x").unwrap();

        let store = AllowedDirs::new(data_dir);
        assert!(add_picked_directory(&store, None).unwrap().is_empty());

        let canonical = fs::canonicalize(&project)
            .unwrap()
            .to_string_lossy()
            .into_owned();
        assert_eq!(
            add_picked_directory(&store, Some(project)).unwrap(),
            vec![canonical.clone()]
        );

        // Canceling a subsequent picker leaves existing entries intact.
        assert_eq!(
            add_picked_directory(&store, None).unwrap(),
            vec![canonical.clone()]
        );

        // Rejecting a non-directory leaves existing entries intact.
        assert_eq!(
            add_picked_directory(&store, Some(file)).unwrap_err().code,
            ErrorCode::InvalidArgument
        );
        assert_eq!(store.list(), vec![canonical]);
    }

    #[test]
    fn verify_login_url_allows_https_and_rejects_unsafe_urls() {
        for allowed in [
            "https://auth.openai.com/device",
            "https://claude.ai/oauth/authorize?client_id=abc",
            "https://accounts.google.com/o/oauth2/v2/auth",
        ] {
            assert!(
                verify_login_url(allowed).is_ok(),
                "expected {allowed} to be allowed"
            );
        }

        for rejected in [
            "http://auth.openai.com/device",
            "javascript:alert(1)",
            "file:///etc/passwd",
            "https://user:pass@auth.openai.com/device",
            "https://user@auth.openai.com/device",
            "not-a-url",
            "",
        ] {
            assert_eq!(
                verify_login_url(rejected).unwrap_err().code,
                ErrorCode::InvalidArgument,
                "expected {rejected} to be rejected"
            );
        }
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn linux_package_keeps_the_sidecar_in_bin() {
        let prefix = Prefix::new("packaged");
        let packaged = prefix.0.join("bin").join(PROGRAM);
        fs::write(&packaged, "").unwrap();

        assert_eq!(sidecar(&prefix.0.join("share/DeliDev/delidev")), packaged);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn linux_app_outside_the_package_keeps_the_sidecar_beside_it() {
        let prefix = Prefix::new("unpackaged");
        // Each app has a `bin` directory with a `byoa` in its third ancestor,
        // where the package layout has it.
        for (directory, bin) in [
            ("opt/DeliDev", "bin"),
            ("home/u/Apps/DeliDev", "home/u/bin"),
            ("share/OtherApp", "bin"),
        ] {
            let app = prefix.0.join(directory).join("delidev");
            let beside = app.with_file_name(PROGRAM);
            fs::create_dir_all(app.parent().unwrap()).unwrap();
            fs::create_dir_all(prefix.0.join(bin)).unwrap();
            fs::write(prefix.0.join(bin).join(PROGRAM), "").unwrap();

            // The missing file makes the plugin report `CommandNotFound`.
            assert_eq!(sidecar(&app), beside, "{directory}");
            assert!(!beside.exists(), "{directory}");

            fs::write(&beside, "").unwrap();
            assert_eq!(sidecar(&app), beside, "{directory}");
        }
    }
}
