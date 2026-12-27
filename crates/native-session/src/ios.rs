// SPDX-License-Identifier: Apache-2.0

use security_framework::{
    access_control::{ProtectionMode, SecAccessControl},
    passwords::{self, PasswordOptions},
};
use security_framework_sys::base::errSecItemNotFound;

use super::{DeviceStore, Secret, StorageError, Store};

impl Store for DeviceStore {
    fn load(&self) -> Result<Option<Secret>, StorageError> {
        match passwords::get_generic_password(self.app, &self.account) {
            Ok(bytes) => String::from_utf8(bytes)
                .map(Secret::new)
                .map(Some)
                .map_err(|_| StorageError),
            Err(e) if e.code() == errSecItemNotFound => Ok(None),
            Err(_) => Err(StorageError),
        }
    }

    fn save(&self, refresh: &str) -> Result<(), StorageError> {
        let mut options = PasswordOptions::new_generic_password(self.app, &self.account);
        options.set_access_control(
            SecAccessControl::create_with_protection(
                Some(ProtectionMode::AccessibleAfterFirstUnlockThisDeviceOnly),
                0,
            )
            .map_err(|_| StorageError)?,
        );
        passwords::set_generic_password_options(refresh.as_bytes(), options)
            .map_err(|_| StorageError)
    }

    fn clear(&self) -> Result<(), StorageError> {
        match passwords::delete_generic_password(self.app, &self.account) {
            Ok(()) => Ok(()),
            Err(e) if e.code() == errSecItemNotFound => Ok(()),
            Err(_) => Err(StorageError),
        }
    }
}
