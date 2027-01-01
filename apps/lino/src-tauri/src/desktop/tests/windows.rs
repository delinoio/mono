// SPDX-License-Identifier: Apache-2.0
use super::select;

#[test]
fn removal_selects_the_architecture_package_without_hyper_v() {
    assert_eq!(select("x86_64", true, false), Some("windows-amd64"));
    assert_eq!(select("aarch64", true, false), Some("windows-arm64"));
    assert_eq!(select("x86_64", false, false), None);
    assert_eq!(select("aarch64", false, false), None);
    assert_eq!(select("x86_64", false, true), Some("windows-amd64"));
    assert_eq!(select("aarch64", false, true), Some("windows-arm64"));
    assert_eq!(select("x86_64", true, true), Some("windows-amd64"));
    assert_eq!(select("unknown", false, true), None);
    assert_eq!(select("unknown", true, false), None);
}
