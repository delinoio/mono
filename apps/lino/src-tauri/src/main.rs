// SPDX-License-Identifier: Apache-2.0
#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

#[cfg(any(target_os = "macos", windows, target_os = "linux"))]
fn main() {
    lino_lib::run();
}

#[cfg(not(any(target_os = "macos", windows, target_os = "linux")))]
fn main() {
    eprintln!("Lino Desktop requires Linux, macOS or Windows.");
    std::process::exit(1);
}
