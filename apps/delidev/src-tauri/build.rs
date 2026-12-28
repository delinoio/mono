// SPDX-License-Identifier: Apache-2.0

fn main() {
    // The launch tests start the real executable, which finds `libcef.so` next
    // to itself (`$ORIGIN`). Only the `cef-dll-sys` build script copies it
    // there, and Cargo does not track that copy. A restored CI cache can keep
    // the build script result without the copy, and a separate Cargo build
    // directory receives the copy instead of the target directory. The tests
    // therefore load the library from the CEF distribution that the link used.
    // Only Linux targets depend on `cef-dll-sys` directly, so the variable is
    // absent on the other targets. Remove this together with that dependency.
    println!("cargo::rerun-if-env-changed=DEP_CEF_DLL_WRAPPER_CEF_DIR");
    if let Ok(cef_dir) = std::env::var("DEP_CEF_DLL_WRAPPER_CEF_DIR") {
        println!("cargo::rustc-env=DELIDEV_CEF_DIR={cef_dir}");
    }

    tauri_build::build()
}
