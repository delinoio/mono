// SPDX-License-Identifier: Apache-2.0

//! The copy of the vault that settings sync stores outside the device.
//!
//! The copy uses the envelope of the vault file with a key of its own, because
//! every device has another key for its local file. `keyWraps` contains this
//! key encrypted with a key that Argon2id derives from the passphrase.

use argon2::{Algorithm, Argon2, Params, Version};
use base64::{Engine, engine::general_purpose::STANDARD as BASE64};
use chacha20poly1305::{
    KeyInit, XChaCha20Poly1305,
    aead::{Aead, Payload},
};
use icu_normalizer::ComposingNormalizerBorrowed;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use uuid::Uuid;
use zeroize::Zeroizing;

use super::{
    VaultError,
    envelope::{self, Opened},
    key_store::{KEY_BYTES, VaultKey},
    record::{Contents, Record},
};

const NONCE_BYTES: usize = 24;
const SALT_BYTES: usize = 16;
const WRAP_TYPE: &str = "passphrase-argon2id";

/// The cost of the derivation.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Cost {
    pub memory_kib: u32,
    pub iterations: u32,
    pub parallelism: u32,
}

impl Cost {
    /// The second recommended option of RFC 9106. Phones have enough memory for
    /// it. <https://www.rfc-editor.org/rfc/rfc9106#section-4>
    pub const RECOMMENDED: Self = Self {
        memory_kib: 64 * 1024,
        iterations: 3,
        parallelism: 4,
    };

    /// The cost comes from a file that another person could have changed. These
    /// limits keep it from using all memory or time of the device.
    const fn is_acceptable(self) -> bool {
        self.memory_kib <= 1024 * 1024 && self.iterations <= 16 && self.parallelism <= 16
    }
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Wrap {
    r#type: String,
    #[serde(flatten)]
    cost: Cost,
    salt: String,
    nonce: String,
    ciphertext: String,
}

impl Wrap {
    /// Ties the ciphertext to its use and to the cost.
    fn associated_data(cost: Cost) -> Vec<u8> {
        let Cost {
            memory_kib,
            iterations,
            parallelism,
        } = cost;
        format!("delidev-vault-key:{WRAP_TYPE}:{memory_kib}:{iterations}:{parallelism}")
            .into_bytes()
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum UnwrapError {
    /// Another passphrase, or a changed wrap. The cipher cannot tell them
    /// apart.
    WrongPassphrase,
    /// No wrap in a form that this app version can read.
    Unsupported,
}

fn cipher(passphrase: &str, salt: &[u8], cost: Cost) -> Option<XChaCha20Poly1305> {
    let params = Params::new(
        cost.memory_kib,
        cost.iterations,
        cost.parallelism,
        Some(KEY_BYTES),
    )
    .ok()?;
    // Keyboards of different systems encode the same letter in different ways.
    let passphrase = Zeroizing::new(
        ComposingNormalizerBorrowed::new_nfc()
            .normalize(passphrase)
            .into_owned(),
    );
    let mut key = Zeroizing::new([0; KEY_BYTES]);
    Argon2::new(Algorithm::Argon2id, Version::V0x13, params)
        .hash_password_into(passphrase.as_bytes(), salt, key.as_mut())
        .ok()?;
    Some(XChaCha20Poly1305::new((&*key).into()))
}

/// Encrypts the key of a copy with a passphrase. This takes a noticeable time.
pub fn wrap_key(key: &VaultKey, passphrase: &str, cost: Cost) -> Result<Value, VaultError> {
    let mut salt = [0; SALT_BYTES];
    let mut nonce = [0; NONCE_BYTES];
    getrandom::fill(&mut salt).map_err(|_| VaultError::Internal)?;
    getrandom::fill(&mut nonce).map_err(|_| VaultError::Internal)?;
    let ciphertext = cipher(passphrase, &salt, cost)
        .ok_or(VaultError::Internal)?
        .encrypt(
            &nonce.into(),
            Payload {
                msg: key.as_bytes(),
                aad: &Wrap::associated_data(cost),
            },
        )
        .map_err(|_| VaultError::Internal)?;
    serde_json::to_value(Wrap {
        r#type: WRAP_TYPE.to_owned(),
        cost,
        salt: BASE64.encode(salt),
        nonce: BASE64.encode(nonce),
        ciphertext: BASE64.encode(ciphertext),
    })
    .map_err(|_| VaultError::Internal)
}

/// Finds the key of a copy with a passphrase.
pub fn unwrap_key(wraps: &[Value], passphrase: &str) -> Result<VaultKey, UnwrapError> {
    let mut result = Err(UnwrapError::Unsupported);
    for wrap in wraps {
        let Ok(wrap) = Wrap::deserialize(wrap) else {
            continue;
        };
        if wrap.r#type != WRAP_TYPE || !wrap.cost.is_acceptable() {
            continue;
        }
        let open = || {
            let decode = |text: &str| BASE64.decode(text).ok();
            let nonce: [u8; NONCE_BYTES] = decode(&wrap.nonce)?.try_into().ok()?;
            let key = cipher(passphrase, &decode(&wrap.salt)?, wrap.cost)?
                .decrypt(
                    &nonce.into(),
                    Payload {
                        msg: &decode(&wrap.ciphertext)?,
                        aad: &Wrap::associated_data(wrap.cost),
                    },
                )
                .map(Zeroizing::new)
                .ok()?;
            VaultKey::from_slice(&key)
        };
        match open() {
            Some(key) => return Ok(key),
            None => result = Err(UnwrapError::WrongPassphrase),
        }
    }
    result
}

/// Encrypts the records that may leave the device. The copy names no device.
pub fn seal_copy(
    key: &VaultKey,
    key_wraps: Vec<Value>,
    records: Vec<Record>,
) -> Result<Vec<u8>, VaultError> {
    let mut contents = Contents::new(Uuid::nil());
    // `merge` ignores the records that belong to one device.
    contents.merge(records);
    envelope::seal(
        key,
        &Opened {
            contents,
            key_wraps,
        },
    )
}

/// Reads the encrypted keys of a copy without a key.
pub fn copy_key_wraps(bytes: &[u8]) -> Result<Vec<Value>, VaultError> {
    envelope::key_wraps(bytes)
}

/// Decrypts a copy and returns its records.
pub fn open_copy(key: &VaultKey, bytes: &[u8]) -> Result<Vec<Record>, VaultError> {
    Ok(envelope::open(key, bytes)?
        .contents
        .synced_records()
        .into_values()
        .collect())
}

#[cfg(test)]
pub const TEST_COST: Cost = Cost {
    memory_kib: 64,
    iterations: 1,
    parallelism: 1,
};

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        secret::Secret,
        vault::record::{Credential, RecordScope},
    };

    #[test]
    fn only_the_passphrase_finds_the_key() {
        let key = VaultKey::generate().unwrap();
        let wrap = wrap_key(&key, "correct horse", TEST_COST).unwrap();
        let future = serde_json::json!({ "type": "future" });

        assert_eq!(
            unwrap_key(&[future.clone(), wrap.clone()], "correct horse"),
            Ok(key)
        );
        assert_eq!(
            unwrap_key(&[wrap], "correct horsf"),
            Err(UnwrapError::WrongPassphrase)
        );
        assert_eq!(unwrap_key(&[future], "a"), Err(UnwrapError::Unsupported));
    }

    #[test]
    fn every_wrap_has_another_salt() {
        let key = VaultKey::generate().unwrap();
        let wrap = || wrap_key(&key, "same", TEST_COST).unwrap();
        assert_ne!(wrap()["salt"], wrap()["salt"]);
    }

    #[test]
    fn the_encoding_of_a_letter_does_not_matter() {
        let key = VaultKey::generate().unwrap();
        let wrap = wrap_key(&key, "caf\u{e9} \u{d55c}", TEST_COST).unwrap();
        let decomposed = "cafe\u{301} \u{1112}\u{1161}\u{11ab}";
        assert_eq!(unwrap_key(&[wrap], decomposed), Ok(key));
    }

    #[test]
    fn a_changed_wrap_is_rejected_without_a_large_cost() {
        let key = VaultKey::generate().unwrap();
        let wrap = wrap_key(&key, "a", TEST_COST).unwrap();
        for (field, value, expected) in [
            ("iterations", 2.into(), UnwrapError::WrongPassphrase),
            ("salt", "AAAA".into(), UnwrapError::WrongPassphrase),
            ("ciphertext", "?".into(), UnwrapError::WrongPassphrase),
            ("memoryKib", u32::MAX.into(), UnwrapError::Unsupported),
            ("iterations", 1_000_000.into(), UnwrapError::Unsupported),
            ("salt", Value::Null, UnwrapError::Unsupported),
        ] {
            let mut changed = wrap.clone();
            changed[field] = value;
            assert_eq!(unwrap_key(&[changed], "a"), Err(expected), "{field}");
        }
    }

    /// The recommended cost takes some seconds in a debug build, so only this
    /// test uses it.
    #[test]
    fn the_recommended_cost_is_acceptable() {
        assert!(Cost::RECOMMENDED.is_acceptable());
        assert!(cipher("a", &[0; SALT_BYTES], Cost::RECOMMENDED).is_some());
    }

    #[test]
    fn a_copy_contains_no_record_of_the_device() {
        let key = VaultKey::generate().unwrap();
        let mut contents = Contents::new(Uuid::now_v7());
        let token = |text: &str| Credential::Token {
            token: Secret::new(text),
        };
        contents.set_credential(Uuid::now_v7(), RecordScope::Synced, token("synced"), 1);
        contents.set_credential(Uuid::now_v7(), RecordScope::Device, token("device"), 1);

        let records = contents.records.into_values().collect();
        let copy = seal_copy(&key, vec![Value::Null], records).unwrap();

        assert_eq!(copy_key_wraps(&copy).unwrap(), [Value::Null]);
        let opened = envelope::open(&key, &copy).unwrap().contents;
        assert_eq!(opened.device_id, Uuid::nil());
        let json = serde_json::to_string(&open_copy(&key, &copy).unwrap()).unwrap();
        assert!(
            json.contains("synced") && !json.contains("\"device\""),
            "{json}"
        );
        assert_eq!(
            open_copy(&VaultKey::generate().unwrap(), &copy),
            Err(VaultError::Damaged)
        );
    }
}
