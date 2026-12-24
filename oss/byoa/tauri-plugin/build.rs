// SPDX-License-Identifier: Apache-2.0

fn main() {
    tauri_plugin::Builder::new(&["connect", "send", "close"]).build();
}
