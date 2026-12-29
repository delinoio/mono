// SPDX-License-Identifier: Apache-2.0
use std::{
    io,
    os::unix::fs::{FileTypeExt, MetadataExt},
    path::Path,
    process::Command,
};

use security_framework::passwords::{
    PasswordOptions, delete_generic_password, generic_password, set_generic_password,
};
use tokio::net::UnixStream;

const SOCKET: &str = "/var/run/ownsand-agent.sock";
const SERVICE: &str = "io.delino.lino";
const ACCOUNT: &str = "ownsand-enrollment";
pub const PACKAGE: &str = "ownsand.pkg";

pub fn installed() -> bool {
    Path::new("/Library/LaunchDaemons/io.delino.ownsand-agent.plist").exists()
}

pub fn platform() -> Option<&'static str> {
    cfg!(target_arch = "aarch64").then_some("darwin-arm64")
}

pub async fn connect() -> io::Result<UnixStream> {
    let stat = std::fs::symlink_metadata(SOCKET)?;
    if stat.uid() != 0 || !stat.file_type().is_socket() {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    let stream = UnixStream::connect(SOCKET).await?;
    if stream.peer_cred()?.uid() != 0 {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    Ok(stream)
}

pub fn pending() -> Result<Option<Vec<u8>>, &'static str> {
    match generic_password(PasswordOptions::new_generic_password(SERVICE, ACCOUNT)) {
        Ok(data) => Ok(Some(data)),
        Err(error) if error.code() == -25300 => Ok(None), // errSecItemNotFound
        Err(_) => Err("permission_denied"),
    }
}

pub fn save(data: &[u8]) -> Result<(), &'static str> {
    set_generic_password(SERVICE, ACCOUNT, data).map_err(|_| "permission_denied")
}

pub fn forget() -> Result<(), &'static str> {
    match delete_generic_password(SERVICE, ACCOUNT) {
        Ok(()) => Ok(()),
        Err(error) if error.code() == -25300 => Ok(()), // errSecItemNotFound
        Err(_) => Err("permission_denied"),
    }
}

pub fn install(path: &Path) -> io::Result<bool> {
    // Wait for the macOS Installer to finish before cleaning the staged
    // package.
    Ok(Command::new("/usr/bin/open")
        .args(["-W", "-n"])
        .arg(path)
        .status()?
        .success())
}

pub fn remove() -> io::Result<bool> {
    Ok(Command::new("/usr/bin/osascript").args(["-e",r#"do shell script "/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall" with administrator privileges"#]).output()?.status.success())
}

/// Only the currently running Lino application bundle is eligible for Trash.
/// Never use a webview-supplied path, or delete a parent of a development
/// build.
pub fn uninstall_desktop() -> io::Result<()> {
    use objc2_foundation::{NSFileManager, NSURL};
    let exe = std::env::current_exe()?.canonicalize()?;
    let bundle = exe
        .ancestors()
        .nth(3)
        .filter(|dir| {
            dir.file_name().is_some_and(|name| name == "Lino.app")
                && exe
                    .parent()
                    .is_some_and(|p| p == dir.join("Contents/MacOS"))
                && dir.join("Contents/Info.plist").is_file()
        })
        .ok_or(io::ErrorKind::InvalidInput)?;
    let url = NSURL::from_directory_path(bundle).ok_or(io::ErrorKind::InvalidInput)?;
    NSFileManager::defaultManager()
        .trashItemAtURL_resultingItemURL_error(&url, None)
        .map_err(|_| io::ErrorKind::PermissionDenied.into())
}
