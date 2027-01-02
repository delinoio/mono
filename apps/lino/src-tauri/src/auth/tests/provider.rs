// SPDX-License-Identifier: Apache-2.0

use super::Auth;

#[test]
fn auth_client_builds_with_the_platform_tls_backend() {
    assert!(Auth::new().is_ok());
}
