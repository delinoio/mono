// SPDX-License-Identifier: Apache-2.0

use super::{HttpClient, Limits};

#[test]
fn http_client_installs_the_rustls_provider() {
    HttpClient::new(Limits::default()).unwrap();

    let provider = rustls::crypto::CryptoProvider::get_default().unwrap();
    assert_eq!(
        provider.cipher_suites,
        rustls::crypto::ring::DEFAULT_CIPHER_SUITES,
    );
}
