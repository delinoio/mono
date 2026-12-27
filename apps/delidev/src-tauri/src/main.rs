// SPDX-License-Identifier: Apache-2.0

// Prevents an additional console window on Windows in release builds.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

fn main() {
    // This must come first: the CEF entry point of `run` panics on an `argv[0]`
    // that is not valid UTF-8.
    #[cfg(target_os = "linux")]
    delidev_lib::restart_with_utf8_argv0();
    delidev_lib::run();
}
