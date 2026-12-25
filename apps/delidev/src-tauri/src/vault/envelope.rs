// SPDX-License-Identifier: Apache-2.0

//! The encrypted envelope of the vault content.

use base64::{Engine, engine::general_purpose::STANDARD as BASE64};
use chacha20poly1305::{
    KeyInit, XChaCha20Poly1305,
    aead::{Aead, Payload},
};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use zeroize::Zeroizing;

use super::{VaultError, key_store::VaultKey, record::Contents};

const FORMAT: &str = "delidev-vault";
const VERSION: u32 = 1;
const NONCE_BYTES: usize = 24;

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Envelope {
    format: String,
    version: u32,
    /// Copies of the key, each encrypted with another key. The copy of settings
    /// sync has one that a passphrase opens. The local file has none. A write
    /// keeps the entries of a newer version.
    #[serde(default)]
    key_wraps: Vec<Value>,
    nonce: String,
    ciphertext: String,
}

/// The fields that every version of the envelope has.
#[derive(Deserialize)]
struct Header {
    format: String,
    version: u32,
}

/// Decrypted content together with the parts of the envelope that a write
/// keeps.
#[derive(Debug, Clone, PartialEq)]
pub struct Opened {
    pub contents: Contents,
    pub key_wraps: Vec<Value>,
}

/// The authenticated header, so that nobody can relabel a ciphertext.
fn associated_data(version: u32) -> Vec<u8> {
    format!("{FORMAT}:{version}").into_bytes()
}

pub fn seal(key: &VaultKey, opened: &Opened) -> Result<Vec<u8>, VaultError> {
    let mut nonce = [0; NONCE_BYTES];
    getrandom::fill(&mut nonce).map_err(|_| VaultError::Internal)?;
    let plaintext =
        Zeroizing::new(serde_json::to_vec(&opened.contents).map_err(|_| VaultError::Internal)?);
    let ciphertext = XChaCha20Poly1305::new(key.as_bytes().into())
        .encrypt(
            &nonce.into(),
            Payload {
                msg: &plaintext,
                aad: &associated_data(VERSION),
            },
        )
        .map_err(|_| VaultError::Internal)?;

    serde_json::to_vec(&Envelope {
        format: FORMAT.to_owned(),
        version: VERSION,
        key_wraps: opened.key_wraps.clone(),
        nonce: BASE64.encode(nonce),
        ciphertext: BASE64.encode(ciphertext),
    })
    .map_err(|_| VaultError::Internal)
}

/// Checks the format and version without a key.
pub fn check_header(bytes: &[u8]) -> Result<(), VaultError> {
    let header: Header = serde_json::from_slice(bytes).map_err(|_| VaultError::Damaged)?;
    if header.format != FORMAT || header.version == 0 {
        Err(VaultError::Damaged)
    } else if header.version > VERSION {
        Err(VaultError::UnsupportedVersion)
    } else {
        Ok(())
    }
}

/// Reads the encrypted keys without a key.
pub fn key_wraps(bytes: &[u8]) -> Result<Vec<Value>, VaultError> {
    check_header(bytes)?;
    let envelope: Envelope = serde_json::from_slice(bytes).map_err(|_| VaultError::Damaged)?;
    Ok(envelope.key_wraps)
}

/// Decrypts an envelope. A wrong key and changed data give the same error,
/// because the cipher cannot tell them apart.
pub fn open(key: &VaultKey, bytes: &[u8]) -> Result<Opened, VaultError> {
    check_header(bytes)?;
    let envelope: Envelope = serde_json::from_slice(bytes).map_err(|_| VaultError::Damaged)?;
    let decode = |text: &str| BASE64.decode(text).map_err(|_| VaultError::Damaged);
    let nonce: [u8; NONCE_BYTES] = decode(&envelope.nonce)?
        .try_into()
        .map_err(|_| VaultError::Damaged)?;
    let plaintext = XChaCha20Poly1305::new(key.as_bytes().into())
        .decrypt(
            &nonce.into(),
            Payload {
                msg: &decode(&envelope.ciphertext)?,
                aad: &associated_data(envelope.version),
            },
        )
        .map(Zeroizing::new)
        .map_err(|_| VaultError::Damaged)?;

    Ok(Opened {
        contents: serde_json::from_slice(&plaintext).map_err(|_| VaultError::Damaged)?,
        key_wraps: envelope.key_wraps,
    })
}

#[cfg(test)]
mod tests {
    use uuid::Uuid;

    use super::*;

    fn opened() -> Opened {
        Opened {
            contents: Contents::new(Uuid::from_u128(1)),
            key_wraps: vec![serde_json::json!({ "type": "future" })],
        }
    }

    #[test]
    fn round_trip_keeps_content_and_key_wraps() {
        let key = VaultKey::generate().unwrap();

        let sealed = seal(&key, &opened()).unwrap();

        assert_eq!(open(&key, &sealed).unwrap(), opened());
    }

    #[test]
    fn every_write_uses_another_nonce_and_hides_the_content() {
        let key = VaultKey::generate().unwrap();

        let first = seal(&key, &opened()).unwrap();

        assert_ne!(first, seal(&key, &opened()).unwrap());
        assert!(!String::from_utf8(first).unwrap().contains("deviceId"));
    }

    #[test]
    fn rejects_another_key_and_changed_data() {
        let key = VaultKey::generate().unwrap();
        let sealed = seal(&key, &opened()).unwrap();
        assert_eq!(
            open(&VaultKey::generate().unwrap(), &sealed),
            Err(VaultError::Damaged)
        );

        let mut envelope: Envelope = serde_json::from_slice(&sealed).unwrap();
        let mut ciphertext = BASE64.decode(&envelope.ciphertext).unwrap();
        ciphertext[0] ^= 1;
        envelope.ciphertext = BASE64.encode(ciphertext);
        assert_eq!(
            open(&key, &serde_json::to_vec(&envelope).unwrap()),
            Err(VaultError::Damaged)
        );
    }

    #[test]
    fn rejects_truncated_foreign_and_newer_files() {
        let key = VaultKey::generate().unwrap();
        let sealed = seal(&key, &opened()).unwrap();

        for bytes in [&b""[..], b"null", b"{}", &sealed[..sealed.len() / 2]] {
            assert_eq!(open(&key, bytes), Err(VaultError::Damaged));
        }
        assert_eq!(
            check_header(br#"{"format":"other","version":1}"#),
            Err(VaultError::Damaged)
        );
        // A newer version can change every other field.
        assert_eq!(
            check_header(br#"{"format":"delidev-vault","version":2}"#),
            Err(VaultError::UnsupportedVersion)
        );
    }
}
