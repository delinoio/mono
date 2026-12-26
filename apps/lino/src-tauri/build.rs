// SPDX-License-Identifier: Apache-2.0
fn main() {
    #[cfg(target_os = "macos")]
    {
        println!("cargo:rerun-if-changed=src/desktop/recognize.m");
        cc::Build::new()
            .file("src/desktop/recognize.m")
            .flag("-fobjc-arc")
            .compile("lino_recognition");
        for framework in ["Foundation", "Vision", "ImageIO", "PDFKit"] {
            println!("cargo:rustc-link-lib=framework={framework}");
        }
    }
    #[cfg(any(target_os = "macos", windows))]
    tauri_build::build();
}
