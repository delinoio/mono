// SPDX-License-Identifier: Apache-2.0

const COMMANDS: &[&str] = &["connect", "send", "disconnect"];

fn main() {
    tauri_plugin::Builder::new(COMMANDS).build();
}
