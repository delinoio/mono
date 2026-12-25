// SPDX-License-Identifier: Apache-2.0

//! Connects the frontend to the `byoa` command that ships with the app.
//!
//! `byoa-sidecar.mjs` builds the command and adds it to the bundles.

use std::path::{Path, PathBuf};

use tauri::{Runtime, plugin::TauriPlugin, utils::platform::current_exe};
use tauri_plugin_byoa::Policy;

/// The file name of the sidecar. Keep it equal to `sidecarName` in
/// `byoa-sidecar.mjs`.
#[cfg(windows)]
const PROGRAM: &str = "delidev-byoa.exe";
#[cfg(not(windows))]
const PROGRAM: &str = "delidev-byoa";

/// Returns the plugin that starts the sidecar. The policy permits no run yet,
/// because the app has no project directory that the user selected. The
/// frontend can already list the agents and start a login.
pub fn plugin<R: Runtime>() -> TauriPlugin<R> {
    tauri_plugin_byoa::init(|_app| {
        // The plugin rejects a relative path. Without a known location of the
        // app it therefore reports a missing command and never starts another
        // `byoa` from `PATH`.
        let command = current_exe().map_or_else(|_| PROGRAM.into(), |app| sidecar(&app));
        Policy::new().command_path(command)
    })
}

/// Finds the sidecar of the app executable `app`.
fn sidecar(app: &Path) -> PathBuf {
    let beside = app.with_file_name(PROGRAM);
    // Debian and RPM packages with CEF move the app executable from `/usr/bin`
    // to `/usr/share/DeliDev`, next to `libcef.so`, but not the sidecar.
    // Remove this when the Tauri bundler keeps both in one directory.
    if cfg!(target_os = "linux")
        && !beside.is_file()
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

    #[cfg(target_os = "linux")]
    #[test]
    fn linux_package_keeps_the_sidecar_in_bin() {
        let prefix = Prefix::new("packaged");
        let packaged = prefix.0.join("bin").join(PROGRAM);
        fs::write(&packaged, "").unwrap();

        assert_eq!(sidecar(&prefix.0.join("share/DeliDev/delidev")), packaged);
    }
}
