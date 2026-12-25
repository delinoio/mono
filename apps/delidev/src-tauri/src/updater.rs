// SPDX-License-Identifier: Apache-2.0

//! Automatic updates of the desktop app.
//!
//! After each start, the app looks for a newer release, downloads it to its
//! cache directory and verifies the signature. It installs the update when it
//! exits, so the next start runs the new version. An update never replaces
//! files of a running app: CEF starts helper processes from the bundle at any
//! time, and a helper of another version cannot work with the running app.

use std::{
    fs, io,
    path::{Path, PathBuf},
    sync::Mutex,
};

use tauri::{
    AppHandle, Manager, Runtime,
    utils::{config::BundleType, platform::bundle_type},
};
use tauri_plugin_updater::{Update, UpdaterExt};

/// The plugin name, which is also the key of its configuration.
const PLUGIN: &str = "updater";

/// The directory for downloaded updates in the cache directory of the app.
const DOWNLOADS: &str = "updates";

/// The verified update that the app installs when it exits.
struct Ready(Mutex<Option<(Update, PathBuf)>>);

/// Adds the updater and starts the search for an update.
///
/// A build without a release public key, a development build and a bundle that
/// cannot update itself do nothing.
pub fn start<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<()> {
    let bundle = bundle_type();
    if tauri::is_dev() || !has_public_key(app.config()) || !updates_itself(bundle.as_ref()) {
        tracing::info!(?bundle, "automatic updates are off");
        return Ok(());
    }
    app.plugin(tauri_plugin_updater::Builder::new().build())?;
    app.manage(Ready(Mutex::new(None)));
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        match prepare(&app).await {
            Ok(Some(version)) => {
                tracing::info!(version, "an update is ready and installs on exit");
            }
            Ok(None) => tracing::info!("the app is up to date"),
            Err(error) => tracing::warn!(%error, "could not prepare an update"),
        }
    });
    Ok(())
}

/// Installs the update that is ready. Call this only while the app exits.
///
/// On Windows, a successful call starts the installer and ends the process.
pub fn install_on_exit<R: Runtime>(app: &AppHandle<R>) {
    let Some((update, package)) = app
        .try_state::<Ready>()
        .and_then(|ready| ready.0.lock().ok()?.take())
    else {
        return;
    };
    let version = update.version.clone();
    tracing::info!(version, "installing the update");
    // The user closed the app, so the installer must not start it again.
    match install(update.restart_after_install(false), &package) {
        Ok(()) => tracing::info!(version, "installed the update"),
        Err(error) => tracing::warn!(version, %error, "could not install the update"),
    }
}

type Result<T> = std::result::Result<T, Box<dyn std::error::Error + Send + Sync>>;

async fn prepare<R: Runtime>(app: &AppHandle<R>) -> Result<Option<String>> {
    let directory = app.path().app_cache_dir()?.join(DOWNLOADS);
    let Some(update) = app.updater()?.check().await? else {
        // A file here is an installed or a withdrawn update.
        remove_directory(&directory)?;
        return Ok(None);
    };
    ensure_replaceable(&tauri::process::current_binary(&app.env())?)?;
    let version = update.version.clone();
    // The version is a semantic version, so it is a valid file name.
    let package = directory.join(&version);
    // The app can end without an installation, for example when the computer
    // shuts down. Do not download the same update again after that.
    let downloaded = fs::read(&package).is_ok_and(|bytes| update.verify(&bytes).is_ok());
    if !downloaded {
        tracing::info!(version, "downloading an update");
        let bytes = update.download(|_, _| {}, || {}).await?;
        remove_directory(&directory)?;
        fs::create_dir_all(&directory)?;
        fs::write(&package, bytes)?;
    }
    if let Ok(mut ready) = app.state::<Ready>().0.lock() {
        *ready = Some((update, package));
    }
    Ok(Some(version))
}

fn install(update: Update, package: &Path) -> Result<()> {
    // `install` verifies the signature again, because another process can
    // change a file in the cache directory.
    Ok(update.install(fs::read(package)?)?)
}

/// Whether the build contains the public key of the release signatures.
fn has_public_key(config: &tauri::Config) -> bool {
    config
        .plugins
        .0
        .get(PLUGIN)
        .and_then(|updater| updater.get("pubkey")?.as_str())
        .is_some_and(|key| !key.is_empty())
}

/// Whether the updater replaces a bundle without a question to the user. A
/// Debian or RPM package belongs to the package manager and needs a password.
fn updates_itself(bundle: Option<&BundleType>) -> bool {
    matches!(
        bundle,
        Some(BundleType::App | BundleType::AppImage | BundleType::Nsis)
    )
}

/// Fails when the user cannot replace the macOS app bundle. Without this
/// check, the updater asks for an administrator password while the app exits.
/// This applies to an app of another user, and to an app that macOS runs from
/// a read-only location because the user did not move it from the disk image.
#[cfg(target_os = "macos")]
fn ensure_replaceable(executable: &Path) -> io::Result<()> {
    use rustix::fs::{Access, access};

    // <parent>/DeliDev.app/Contents/MacOS/delidev
    let bundle = executable.ancestors().nth(3);
    let Some((bundle, parent)) = bundle.and_then(|bundle| Some((bundle, bundle.parent()?))) else {
        return Err(io::Error::other("the app does not run from a bundle"));
    };
    if bundle
        .extension()
        .is_none_or(|extension| extension != "app")
    {
        return Err(io::Error::other("the app does not run from a bundle"));
    }
    for path in [bundle, parent] {
        access(path, Access::WRITE_OK)?;
    }
    Ok(())
}

#[cfg(not(target_os = "macos"))]
fn ensure_replaceable(_executable: &Path) -> io::Result<()> {
    Ok(())
}

fn remove_directory(directory: &Path) -> io::Result<()> {
    match fs::remove_dir_all(directory) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => Err(error),
        _ => Ok(()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn config(plugins: serde_json::Value) -> tauri::Config {
        serde_json::from_value(serde_json::json!({
            "identifier": "io.delino.test",
            "plugins": plugins,
        }))
        .unwrap()
    }

    #[test]
    fn a_public_key_turns_updates_on() {
        for plugins in [
            serde_json::json!({}),
            serde_json::json!({ "updater": {} }),
            serde_json::json!({ "updater": { "pubkey": "" } }),
        ] {
            assert!(!has_public_key(&config(plugins)));
        }
        assert!(has_public_key(&config(
            serde_json::json!({ "updater": { "pubkey": "key" } })
        )));
    }

    #[test]
    fn package_managers_own_their_packages() {
        for bundle in [BundleType::App, BundleType::AppImage, BundleType::Nsis] {
            assert!(updates_itself(Some(&bundle)));
        }
        for bundle in [BundleType::Deb, BundleType::Rpm] {
            assert!(!updates_itself(Some(&bundle)));
        }
        assert!(!updates_itself(None));
    }

    /// The plugin reads this configuration only when the app starts, so check
    /// here that it is valid.
    #[test]
    fn the_app_configuration_is_valid() {
        let config: serde_json::Value =
            serde_json::from_str(include_str!("../tauri.conf.json")).unwrap();
        let updater: tauri_plugin_updater::Config =
            serde_json::from_value(config["plugins"][PLUGIN].clone()).unwrap();

        assert!(updater.require_signed_version);
        assert!(!updater.allow_downgrades);
        assert_eq!(
            updater
                .endpoints
                .iter()
                .map(|url| url.as_str())
                .collect::<Vec<_>>(),
            ["https://releases.delino.io/delidev/manifest.json"]
        );
    }

    #[cfg(target_os = "macos")]
    #[test]
    fn only_a_writable_bundle_is_replaceable() {
        use std::os::unix::fs::PermissionsExt;

        let root = std::env::temp_dir().join(format!("delidev-updater-{}", std::process::id()));
        let bundle = root.join("DeliDev.app");
        let executable = bundle.join("Contents/MacOS/delidev");
        fs::create_dir_all(executable.parent().unwrap()).unwrap();

        ensure_replaceable(&executable).unwrap();
        // `cargo run` starts the executable from a plain directory.
        assert!(ensure_replaceable(Path::new("/tmp/target/release/delidev")).is_err());

        fs::set_permissions(&root, fs::Permissions::from_mode(0o555)).unwrap();
        let read_only_parent = ensure_replaceable(&executable);
        fs::set_permissions(&root, fs::Permissions::from_mode(0o755)).unwrap();
        fs::remove_dir_all(&root).unwrap();
        assert_eq!(
            read_only_parent.unwrap_err().kind(),
            io::ErrorKind::PermissionDenied
        );
    }
}
