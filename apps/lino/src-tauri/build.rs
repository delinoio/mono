// SPDX-License-Identifier: Apache-2.0
fn main() {
    #[cfg(target_os = "macos")]
    if std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("macos") {
        println!("cargo:rerun-if-changed=src/desktop/recognize.m");
        cc::Build::new()
            .file("src/desktop/recognize.m")
            .flag("-fobjc-arc")
            .compile("lino_recognition");
        for framework in ["Foundation", "Vision", "ImageIO", "PDFKit"] {
            println!("cargo:rustc-link-lib=framework={framework}");
        }
    }
    if matches!(
        std::env::var("CARGO_CFG_TARGET_OS").as_deref(),
        Ok("linux" | "macos" | "windows" | "ios" | "android")
    ) {
        tauri_build::build();
    }
}
