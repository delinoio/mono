// SPDX-License-Identifier: Apache-2.0
use std::{
    fs::OpenOptions,
    io,
    os::windows::{
        fs::OpenOptionsExt,
        io::{AsRawHandle, IntoRawHandle},
    },
    path::Path,
    process::Command,
    ptr::{null, null_mut},
};

use tokio::net::windows::named_pipe::NamedPipeClient;
use windows_sys::{
    Win32::{
        Foundation::{ERROR_NOT_FOUND, ERROR_SERVICE_DOES_NOT_EXIST, GetLastError, LocalFree},
        Security::{
            Authorization::{GetSecurityInfo, SE_KERNEL_OBJECT},
            Credentials::{
                CRED_PERSIST_LOCAL_MACHINE, CRED_TYPE_GENERIC, CREDENTIALW, CredDeleteW, CredFree,
                CredReadW, CredWriteW,
            },
            IsWellKnownSid, OWNER_SECURITY_INFORMATION, WinLocalSystemSid,
        },
        Storage::FileSystem::{FILE_FLAG_OVERLAPPED, SECURITY_IDENTIFICATION},
        System::Services::{
            CloseServiceHandle, OpenSCManagerW, OpenServiceW, SC_MANAGER_CONNECT,
            SERVICE_QUERY_STATUS,
        },
    },
    core::{PCWSTR, w},
};

const TARGET: PCWSTR = w!("io.delino.lino/ownsand-enrollment");
pub const PACKAGE: &str = "ownsand-setup.exe";

fn has_service(name: PCWSTR) -> io::Result<bool> {
    // SAFETY: the name is a static UTF-16 string. Every successful open has one
    // close.
    unsafe {
        let scm = OpenSCManagerW(null(), null(), SC_MANAGER_CONNECT);
        if scm.is_null() {
            return Err(io::Error::last_os_error());
        }
        let service = OpenServiceW(scm, name, SERVICE_QUERY_STATUS);
        let result = if service.is_null() {
            if GetLastError() == ERROR_SERVICE_DOES_NOT_EXIST {
                Ok(false)
            } else {
                Err(io::Error::last_os_error())
            }
        } else {
            CloseServiceHandle(service);
            Ok(true)
        };
        CloseServiceHandle(scm);
        result
    }
}

pub fn installed() -> bool {
    has_service(w!("ownsand-agent")).unwrap_or(true)
}

fn select(arch: &str, hyper_v: bool, remove: bool) -> Option<&'static str> {
    if !hyper_v && !remove {
        return None;
    }
    match arch {
        "x86_64" => Some("windows-amd64"),
        "aarch64" => Some("windows-arm64"),
        _ => None,
    }
}

pub fn platform() -> Option<&'static str> {
    select(
        std::env::consts::ARCH,
        has_service(w!("vmcompute")).unwrap_or(false),
        false,
    )
}

pub fn removal_platform() -> Option<&'static str> {
    select(std::env::consts::ARCH, false, true)
}

pub async fn connect() -> io::Result<NamedPipeClient> {
    // The management ACL deliberately excludes FILE_CREATE_PIPE_INSTANCE, which
    // GENERIC_WRITE would request. Reject server impersonation of this user.
    let pipe = OpenOptions::new()
        .access_mode(0x0012019b)
        .security_qos_flags(SECURITY_IDENTIFICATION)
        .custom_flags(FILE_FLAG_OVERLAPPED)
        .open(r"\\.\pipe\ownsand-agent")?;
    let mut owner = null_mut();
    let mut descriptor = null_mut();
    // SAFETY: GetSecurityInfo returns owner inside descriptor. Inspect it
    // before LocalFree and pass ownership of the overlapped handle to Tokio
    // only once.
    unsafe {
        let error = GetSecurityInfo(
            pipe.as_raw_handle(),
            SE_KERNEL_OBJECT,
            OWNER_SECURITY_INFORMATION,
            &mut owner,
            null_mut(),
            null_mut(),
            null_mut(),
            &mut descriptor,
        );
        if error != 0 {
            return Err(io::Error::from_raw_os_error(error as i32));
        }
        let trusted = !owner.is_null() && IsWellKnownSid(owner, WinLocalSystemSid) != 0;
        LocalFree(descriptor);
        if !trusted {
            return Err(io::ErrorKind::PermissionDenied.into());
        }
        NamedPipeClient::from_raw_handle(pipe.into_raw_handle())
    }
}

pub fn pending() -> Result<Option<Vec<u8>>, &'static str> {
    let mut entry = null_mut();
    // SAFETY: CredReadW supplies the credential and blob in one allocation.
    // Copy before freeing it, and do not form a slice from a null pointer.
    unsafe {
        if CredReadW(TARGET, CRED_TYPE_GENERIC, 0, &mut entry) == 0 {
            return if GetLastError() == ERROR_NOT_FOUND {
                Ok(None)
            } else {
                Err("permission_denied")
            };
        }
        let credential = &*entry;
        let result = if credential.CredentialBlob.is_null() {
            Err("unavailable")
        } else {
            Ok(Some(
                std::slice::from_raw_parts(
                    credential.CredentialBlob,
                    credential.CredentialBlobSize as usize,
                )
                .to_vec(),
            ))
        };
        CredFree(entry.cast());
        result
    }
}

pub fn save(data: &[u8]) -> Result<(), &'static str> {
    let credential = CREDENTIALW {
        Type: CRED_TYPE_GENERIC,
        TargetName: TARGET.cast_mut(),
        Persist: CRED_PERSIST_LOCAL_MACHINE,
        CredentialBlobSize: data.len().try_into().map_err(|_| "invalid_request")?,
        CredentialBlob: data.as_ptr().cast_mut(),
        ..Default::default()
    };
    // SAFETY: both input pointers remain valid through this synchronous call.
    if unsafe { CredWriteW(&credential, 0) } == 0 {
        return Err("permission_denied");
    }
    Ok(())
}

pub fn forget() -> Result<(), &'static str> {
    // SAFETY: TARGET is a static nul-terminated credential name.
    unsafe {
        if CredDeleteW(TARGET, CRED_TYPE_GENERIC, 0) == 0 && GetLastError() != ERROR_NOT_FOUND {
            return Err("permission_denied");
        }
    }
    Ok(())
}

pub fn install(path: &Path, remove: bool) -> io::Result<bool> {
    // The signed setup executable elevates its own child and waits for it.
    Ok(Command::new(path)
        .arg(if remove { "--uninstall" } else { "--install" })
        .status()?
        .success())
}

pub fn uninstall_desktop() -> io::Result<()> {
    let exe = std::env::current_exe()?.canonicalize()?;
    let path = exe.with_file_name("uninstall.exe");
    if !path.is_file() || path.is_symlink() {
        return Err(io::ErrorKind::NotFound.into());
    }
    Command::new(path).spawn()?;
    Ok(())
}

#[cfg(test)]
#[path = "tests/windows.rs"]
mod tests;
