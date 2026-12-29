// SPDX-License-Identifier: Apache-2.0
use url::Url;

use super::allows_navigation;

#[test]
fn navigation_is_limited_to_the_bundled_origin_and_debug_dev_origin() {
    let dev = Url::parse("http://localhost:7351/ui/").unwrap();
    for bundled in ["tauri://localhost", "http://tauri.localhost"] {
        let base = Url::parse(bundled).unwrap();
        let allows = |destination: &str| {
            allows_navigation(&Url::parse(destination).unwrap(), &base, Some(&dev))
        };
        assert!(allows(&format!("{bundled}/index.html?view=chat#latest")));
        for destination in [
            format!("{bundled}.example/"),
            format!("{bundled}:7351/"),
            format!("blob:{bundled}/test"),
            "https://tauri.localhost/".into(),
            "https://example.invalid/".into(),
            "file:///notes.txt".into(),
            "data:text/plain,notes".into(),
            "blob:http://localhost:7351/test".into(),
            "http://localhost:7352/".into(),
            "https://localhost:7351/".into(),
            "http://127.0.0.1:7351/".into(),
            "http://reader@localhost:7351/".into(),
        ] {
            assert!(!allows(&destination), "{destination}");
        }
        assert_eq!(
            allows("http://localhost:7351/another-page"),
            cfg!(debug_assertions) && tauri::is_dev()
        );
        assert!(!allows_navigation(&dev, &base, None));
    }
}
