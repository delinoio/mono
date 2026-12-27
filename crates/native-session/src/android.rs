// SPDX-License-Identifier: Apache-2.0

use std::collections::HashMap;

use android_native_keyring_store::Store as Keyring;
use keyring_core::{Entry, Error, api::CredentialStoreApi};

use super::{DeviceStore, Secret, StorageError, Store};

impl DeviceStore {
    fn entry(&self) -> keyring_core::Result<Entry> {
        // Tauri's Android runtime initializes ndk-context before app setup.
        let config = HashMap::from([("name", "logto")]);
        let store = match Keyring::new_with_configuration(&config) {
            // A backup can restore encrypted preferences without their
            // device-bound key. Recreate only the unusable Logto store.
            Err(Error::BadStoreFormat(_)) => {
                Keyring::delete(&config)?;
                Keyring::new_with_configuration(&config)?
            }
            result => result?,
        };
        store.build(self.app, &self.account, None)
    }
}

impl Store for DeviceStore {
    fn load(&self) -> Result<Option<Secret>, StorageError> {
        match self.entry().and_then(|entry| entry.get_password()) {
            Ok(value) => Ok(Some(Secret::new(value))),
            Err(Error::NoEntry) => Ok(None),
            Err(_) => Err(StorageError),
        }
    }

    fn save(&self, refresh: &str) -> Result<(), StorageError> {
        self.entry()
            .and_then(|entry| entry.set_password(refresh))
            .map_err(|_| StorageError)
    }

    fn clear(&self) -> Result<(), StorageError> {
        match self.entry().and_then(|entry| entry.delete_credential()) {
            Ok(()) | Err(Error::NoEntry) => Ok(()),
            Err(_) => Err(StorageError),
        }
    }
}
