// SPDX-License-Identifier: Apache-2.0

//! Linux process start work that must run before the CEF entry point.
//!
//! Workaround: the desktop entry attribute, the CEF runtime and the `cef` crate
//! read the arguments with `std::env::args`, which panics on an argument that
//! is not valid UTF-8. Linux accepts any bytes in `argv[0]`, for example the
//! path of a launcher or of a symbolic link. The app therefore restarts itself
//! with a UTF-8 `argv[0]` before any of that code runs.
//!
//! The scope is `argv[0]` on Linux. The other arguments stay byte for byte, and
//! one that is not valid UTF-8 still panics. Remove this module when
//! `tauri-macros`, `tauri-runtime-cef` and `cef` read the arguments with
//! `std::env::args_os`.

use std::{ffi::OsString, os::unix::process::CommandExt, path::Path, process::Command};

/// The `argv[0]` of the restarted process.
const UTF8_ARGV0: &str = env!("CARGO_PKG_NAME");

/// Replaces this process with one that has a UTF-8 `argv[0]`, when the current
/// `argv[0]` is not valid UTF-8. The process ID, the environment and the open
/// file descriptors stay the same.
///
/// The function returns when `argv[0]` is valid UTF-8, or when the restart
/// fails.
pub fn restart_with_utf8_argv0() {
    let mut args = std::env::args_os();
    if args.next().is_none_or(|argv0| argv0.to_str().is_some()) {
        return;
    }

    // The entry point has not started the logger yet.
    crate::logging::init();
    let executable = match std::env::current_exe() {
        Ok(executable) => executable,
        Err(error) => {
            tracing::error!(%error, "cannot find the executable to restart with a UTF-8 argv[0]");
            return;
        }
    };
    tracing::info!("restarting with a UTF-8 argv[0]");
    let error = restart_command(&executable, args).exec();
    tracing::error!(%error, "cannot restart with a UTF-8 argv[0]");
}

/// Builds the command of the restarted process. `args` are the arguments after
/// `argv[0]`.
fn restart_command(executable: &Path, args: impl Iterator<Item = OsString>) -> Command {
    let mut command = Command::new(executable);
    command.arg0(UTF8_ARGV0).args(args);
    command
}

#[cfg(test)]
mod tests {
    use std::{ffi::OsStr, os::unix::ffi::OsStrExt};

    use super::*;

    #[test]
    fn restart_keeps_the_bytes_of_the_other_arguments() {
        let args = [
            OsString::from("--type=renderer"),
            OsStr::from_bytes(b"/tmp/\xff").to_os_string(),
        ];

        let command = restart_command(Path::new("/usr/bin/delidev"), args.clone().into_iter());

        assert_eq!(command.get_program(), "/usr/bin/delidev");
        assert_eq!(command.get_args().collect::<Vec<_>>(), args);
    }
}
