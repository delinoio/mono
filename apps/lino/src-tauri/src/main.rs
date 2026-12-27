// SPDX-License-Identifier: Apache-2.0
#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

#[cfg(any(target_os = "macos", windows))]
fn main() {
    lino_lib::run();
}

#[cfg(not(any(target_os = "macos", windows)))]
fn main() {
    eprintln!("Lino Desktop requires macOS or Windows.");
    std::process::exit(1);
}
