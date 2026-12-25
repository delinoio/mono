// SPDX-License-Identifier: Apache-2.0

//! The vault key and the operating system's secure storage that holds it.

use std::{fmt, sync::Arc};

use base64::{Engine, engine::general_purpose::STANDARD as BASE64};
use keyring_core::{CredentialStore, Entry};
use zeroize::Zeroizing;

use crate::secret::Secret;

/// Length of an XChaCha20-Poly1305 key.
pub const KEY_BYTES: usize = 32;

/// Names of the entry in secure storage. A change makes every existing vault
/// unreadable.
const KEY_SERVICE: &str = "io.delino.delidev";
const KEY_USER: &str = "vault-key";

/// The random key that encrypts the vault file.
#[derive(Clone, PartialEq, Eq)]
pub struct VaultKey(Zeroizing<[u8; KEY_BYTES]>);

impl VaultKey {
    pub fn generate() -> Result<Self, KeyStoreError> {
        let mut bytes = Zeroizing::new([0; KEY_BYTES]);
        getrandom::fill(bytes.as_mut()).map_err(|_| KeyStoreError::Unavailable)?;
        Ok(Self(bytes))
    }

    pub fn from_slice(bytes: &[u8]) -> Option<Self> {
        bytes.try_into().ok().map(|key| Self(Zeroizing::new(key)))
    }

    pub fn as_bytes(&self) -> &[u8; KEY_BYTES] {
        &self.0
    }

    /// The key as text for a record in the encrypted vault.
    pub fn to_secret(&self) -> Secret {
        Secret::new(BASE64.encode(self.as_bytes()))
    }

    pub fn from_secret(text: &Secret) -> Option<Self> {
        Self::from_slice(&Zeroizing::new(BASE64.decode(text.expose()).ok()?))
    }
}

impl fmt::Debug for VaultKey {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("VaultKey(redacted)")
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, thiserror::Error)]
pub enum KeyStoreError {
    /// Secure storage does not exist, is locked or refused the request.
    #[error("secure storage is not available")]
    Unavailable,
    /// The entry exists, but it does not contain a vault key.
    #[error("the stored vault key is not valid")]
    Malformed,
}

/// Holds the vault key.
pub trait VaultKeyStore: Send + Sync {
    /// Returns `None` when secure storage works and has no key.
    fn load(&self) -> Result<Option<VaultKey>, KeyStoreError>;
    /// Writes the key and replaces an existing one.
    fn store(&self, key: &VaultKey) -> Result<(), KeyStoreError>;
}

/// The secure storage of the running operating system.
pub struct SystemKeyStore;

impl SystemKeyStore {
    // Each call opens the store again. A keyring that the user unlocks or
    // starts after the app therefore works without a restart.
    fn entry() -> keyring_core::Result<Entry> {
        system_entry(KEY_SERVICE, KEY_USER)
    }
}

impl VaultKeyStore for SystemKeyStore {
    fn load(&self) -> Result<Option<VaultKey>, KeyStoreError> {
        match Self::entry().and_then(|entry| entry.get_secret()) {
            Ok(secret) => {
                let secret = Zeroizing::new(secret);
                VaultKey::from_slice(&secret)
                    .map(Some)
                    .ok_or(KeyStoreError::Malformed)
            }
            Err(keyring_core::Error::NoEntry) => Ok(None),
            Err(_) => Err(KeyStoreError::Unavailable),
        }
    }

    fn store(&self, key: &VaultKey) -> Result<(), KeyStoreError> {
        Self::entry()
            .and_then(|entry| entry.set_secret(key.as_bytes()))
            .map_err(|_| KeyStoreError::Unavailable)
    }
}

/// The login keychain. The protected data store needs a provisioning profile,
/// which the Developer ID builds do not have.
#[cfg(target_os = "macos")]
fn system_entry(service: &str, user: &str) -> keyring_core::Result<Entry> {
    let store: Arc<CredentialStore> = apple_native_keyring_store::keychain::Store::new()?;
    Entry::new_in_store(&store, service, user)
}

/// The key never leaves this device, and it is readable after the first unlock
/// so that a check request works while the screen is locked.
#[cfg(target_os = "ios")]
fn system_entry(service: &str, user: &str) -> keyring_core::Result<Entry> {
    let store: Arc<CredentialStore> = apple_native_keyring_store::protected::Store::new()?;
    let modifiers =
        std::collections::HashMap::from([("access-policy", "after-first-unlock-this-device-only")]);
    Entry::new_in_store_with_modifiers(&store, service, user, &modifiers)
}

/// A Keystore key encrypts the entry, which is in the private preferences of
/// the app. The store reads the application context that `tao` registers with
/// `ndk-context` when the activity starts.
#[cfg(target_os = "android")]
fn system_entry(service: &str, user: &str) -> keyring_core::Result<Entry> {
    let configuration = std::collections::HashMap::from([("name", "delidev")]);
    let store: Arc<CredentialStore> =
        android_native_keyring_store::Store::new_with_configuration(&configuration)?;
    Entry::new_in_store(&store, service, user)
}

/// Windows Credential Manager.
#[cfg(windows)]
fn system_entry(service: &str, user: &str) -> keyring_core::Result<Entry> {
    let store: Arc<CredentialStore> = windows_native_keyring_store::Store::new()?;
    Entry::new_in_store(&store, service, user)
}

/// The Secret Service of the desktop session, for example GNOME Keyring or
/// KWallet.
#[cfg(target_os = "linux")]
fn system_entry(service: &str, user: &str) -> keyring_core::Result<Entry> {
    let store: Arc<CredentialStore> = zbus_secret_service_keyring_store::Store::new()?;
    Entry::new_in_store(&store, service, user)
}

#[cfg(test)]
pub mod testing {
    use std::sync::Mutex;

    use super::*;

    /// Secure storage for tests.
    #[derive(Default)]
    pub struct MemoryKeyStore {
        pub key: Mutex<Option<VaultKey>>,
        pub failure: Mutex<Option<KeyStoreError>>,
    }

    impl MemoryKeyStore {
        fn check(&self) -> Result<(), KeyStoreError> {
            self.failure.lock().unwrap().map_or(Ok(()), Err)
        }
    }

    impl VaultKeyStore for MemoryKeyStore {
        fn load(&self) -> Result<Option<VaultKey>, KeyStoreError> {
            self.check()?;
            Ok(self.key.lock().unwrap().clone())
        }

        fn store(&self, key: &VaultKey) -> Result<(), KeyStoreError> {
            self.check()?;
            *self.key.lock().unwrap() = Some(key.clone());
            Ok(())
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keys_are_random_and_hidden_in_debug_output() {
        let key = VaultKey::generate().unwrap();

        assert_ne!(key, VaultKey::generate().unwrap());
        assert_eq!(format!("{key:?}"), "VaultKey(redacted)");
    }

    #[test]
    fn rejects_a_key_with_another_length() {
        assert!(VaultKey::from_slice(&[0; KEY_BYTES - 1]).is_none());
        assert!(VaultKey::from_slice(&[0; KEY_BYTES]).is_some());
    }
}
