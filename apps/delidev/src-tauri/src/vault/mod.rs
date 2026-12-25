// SPDX-License-Identifier: Apache-2.0

//! The encrypted local vault.
//!
//! Every operation reads the file again under a lock, so two app processes and
//! a background check always work on the current content.

mod envelope;
pub mod key_store;
pub mod passphrase;
pub mod record;

use std::{
    fs::{self, File, OpenOptions},
    io::{self, Write},
    path::{Path, PathBuf},
    sync::{Arc, Mutex, MutexGuard, PoisonError},
    time::{SystemTime, UNIX_EPOCH},
};

use serde::Serialize;
use tokio::sync::Notify;
use uuid::Uuid;

use self::{
    envelope::Opened,
    key_store::{KeyStoreError, VaultKey, VaultKeyStore},
    record::Contents,
};
use crate::error::{CommandError, ErrorCode};

const VAULT_FILE: &str = "vault.json";
/// A write goes to this file first. A leftover from an interrupted write is
/// overwritten by the next one.
const TEMPORARY_FILE: &str = "vault.json.tmp";
const LOCK_FILE: &str = "vault.lock";
const REFRESH_LOCK_FILE: &str = "refresh.lock";

#[derive(Debug, Clone, Copy, PartialEq, Eq, thiserror::Error)]
pub enum VaultError {
    #[error("the vault file cannot be decrypted or parsed")]
    Damaged,
    #[error("secure storage has no key for the vault file")]
    KeyMissing,
    #[error("a newer app version wrote the vault file")]
    UnsupportedVersion,
    #[error("the vault is readable")]
    NotDamaged,
    #[error("secure storage is not available")]
    SecureStorage,
    #[error("a vault file operation failed")]
    Storage,
    #[error("the vault could not be encrypted")]
    Internal,
}

impl From<io::Error> for VaultError {
    fn from(_: io::Error) -> Self {
        Self::Storage
    }
}

impl From<VaultError> for ErrorCode {
    fn from(error: VaultError) -> Self {
        match error {
            VaultError::Damaged => Self::VaultDamaged,
            VaultError::KeyMissing => Self::VaultKeyMissing,
            VaultError::UnsupportedVersion => Self::VaultUnsupportedVersion,
            VaultError::NotDamaged => Self::VaultNotDamaged,
            VaultError::SecureStorage => Self::SecureStorageUnavailable,
            VaultError::Storage => Self::StorageFailed,
            VaultError::Internal => Self::Internal,
        }
    }
}

impl From<VaultError> for CommandError {
    fn from(error: VaultError) -> Self {
        ErrorCode::from(error).into()
    }
}

/// Whether the app can use the vault.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum VaultState {
    /// The vault works. It can still be empty.
    Ready,
    Damaged,
    KeyMissing,
    UnsupportedVersion,
    SecureStorageUnavailable,
    StorageFailed,
}

/// Milliseconds since the Unix epoch.
pub fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |elapsed| elapsed.as_millis() as u64)
}

pub struct Vault {
    directory: PathBuf,
    keys: Arc<dyn VaultKeyStore>,
    /// Serializes the threads of this process. The file lock serializes
    /// processes.
    gate: Mutex<()>,
    /// Wakes settings sync after a change of a synced record.
    synced_change: Arc<Notify>,
}

/// Both locks of one operation.
struct Guard<'a> {
    _gate: MutexGuard<'a, ()>,
    _file: File,
}

impl Vault {
    /// `directory` is the private data directory of the app. The first
    /// operation creates it.
    pub fn new(directory: PathBuf, keys: Arc<dyn VaultKeyStore>) -> Self {
        Self {
            directory,
            keys,
            gate: Mutex::new(()),
            synced_change: Arc::default(),
        }
    }

    /// Tells a waiter that a synced record of this process changed.
    pub fn synced_change(&self) -> Arc<Notify> {
        self.synced_change.clone()
    }

    pub fn read(&self) -> Result<Contents, VaultError> {
        let _guard = self.lock()?;
        Ok(match self.load()? {
            Some((_, opened)) => opened.contents,
            // The ID is not stored, because reading an empty vault must not ask
            // for access to secure storage.
            None => Contents::new(Uuid::now_v7()),
        })
    }

    /// Applies `change` and writes the result atomically. When `change` or a
    /// step before the final rename fails, the previous file stays.
    pub fn update<T, E: From<VaultError>>(
        &self,
        change: impl FnOnce(&mut Contents) -> Result<T, E>,
    ) -> Result<T, E> {
        let _guard = self.lock()?;
        let (key, mut opened) = match self.load()? {
            Some(existing) => existing,
            None => (
                self.new_vault_key()?,
                Opened {
                    contents: Contents::new(Uuid::now_v7()),
                    key_wraps: Vec::new(),
                },
            ),
        };
        let before = opened.contents.synced_records();
        let result = change(&mut opened.contents)?;
        self.write(&envelope::seal(&key, &opened)?)?;
        if opened.contents.synced_records() != before {
            self.synced_change.notify_one();
        }
        Ok(result)
    }

    pub fn state(&self) -> VaultState {
        match self.read() {
            // `read` returns neither of the last two errors.
            Ok(_) | Err(VaultError::NotDamaged | VaultError::Internal) => VaultState::Ready,
            Err(VaultError::Damaged) => VaultState::Damaged,
            Err(VaultError::KeyMissing) => VaultState::KeyMissing,
            Err(VaultError::UnsupportedVersion) => VaultState::UnsupportedVersion,
            Err(VaultError::SecureStorage) => VaultState::SecureStorageUnavailable,
            Err(VaultError::Storage) => VaultState::StorageFailed,
        }
    }

    /// Moves a vault file that this device cannot read out of the way, so that
    /// the next write starts an empty vault. The file stays in the directory
    /// under a new name.
    pub fn reset(&self) -> Result<(), VaultError> {
        let _guard = self.lock()?;
        match self.load() {
            Ok(_) => Err(VaultError::NotDamaged),
            Err(VaultError::Damaged | VaultError::KeyMissing) => {
                let name = format!("vault.unreadable-{}.json", Uuid::now_v7());
                fs::rename(self.path(VAULT_FILE), self.path(&name))?;
                self.sync_directory()
            }
            Err(error) => Err(error),
        }
    }

    fn path(&self, name: &str) -> PathBuf {
        self.directory.join(name)
    }

    fn lock(&self) -> Result<Guard<'_>, VaultError> {
        let gate = self.gate.lock().unwrap_or_else(PoisonError::into_inner);
        Ok(Guard {
            _gate: gate,
            _file: self.lock_file(LOCK_FILE)?,
        })
    }

    /// Lets one app process at a time refresh a sign-in, until the caller drops
    /// the file. This waits for the other process, so call it on a thread that
    /// may block. The vault stays usable in the meantime.
    pub fn lock_refresh(&self) -> Result<File, VaultError> {
        self.lock_file(REFRESH_LOCK_FILE)
    }

    fn lock_file(&self, name: &str) -> Result<File, VaultError> {
        Ok(lock_private_file(&self.directory, name)?)
    }

    /// Returns `None` when no vault file exists.
    fn load(&self) -> Result<Option<(VaultKey, Opened)>, VaultError> {
        let bytes = match fs::read(self.path(VAULT_FILE)) {
            Ok(bytes) => bytes,
            Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(None),
            Err(error) => return Err(error.into()),
        };
        envelope::check_header(&bytes)?;
        let key = match self.keys.load() {
            Ok(Some(key)) => key,
            Ok(None) | Err(KeyStoreError::Malformed) => return Err(VaultError::KeyMissing),
            Err(KeyStoreError::Unavailable) => return Err(VaultError::SecureStorage),
        };
        let opened = envelope::open(&key, &bytes)?;
        Ok(Some((key, opened)))
    }

    /// The key for the first write. An existing key is reused, because it can
    /// still open a vault file that `reset` moved.
    fn new_vault_key(&self) -> Result<VaultKey, VaultError> {
        match self.keys.load() {
            Ok(Some(key)) => return Ok(key),
            Ok(None) | Err(KeyStoreError::Malformed) => {}
            Err(KeyStoreError::Unavailable) => return Err(VaultError::SecureStorage),
        }
        let key = VaultKey::generate().map_err(|_| VaultError::Internal)?;
        self.keys
            .store(&key)
            .map_err(|_| VaultError::SecureStorage)?;
        // A store that loses the key would make the new vault unreadable.
        match self.keys.load() {
            Ok(Some(stored)) if stored == key => Ok(key),
            _ => Err(VaultError::SecureStorage),
        }
    }

    fn write(&self, bytes: &[u8]) -> Result<(), VaultError> {
        let temporary = self.path(TEMPORARY_FILE);
        write_private_file(&temporary, bytes)?.sync_all()?;
        fs::rename(&temporary, self.path(VAULT_FILE))?;
        self.sync_directory()
    }

    /// Makes a rename durable. Windows cannot open a directory as a file.
    fn sync_directory(&self) -> Result<(), VaultError> {
        #[cfg(unix)]
        File::open(&self.directory)?.sync_all()?;
        Ok(())
    }
}

/// Options for a file that only the current user can read.
fn private_file_options() -> OpenOptions {
    let mut options = OpenOptions::new();
    options.read(true).write(true).create(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    options
}

/// Waits until no other app process has the lock, and keeps it until the caller
/// drops the file.
pub fn lock_private_file(directory: &Path, name: &str) -> io::Result<File> {
    create_private_directory(directory)?;
    let file = private_file_options()
        .truncate(false)
        .open(directory.join(name))?;
    match file.lock() {
        // A platform without file locks runs one app process.
        Err(error) if error.kind() != io::ErrorKind::Unsupported => Err(error),
        _ => Ok(file),
    }
}

/// Creates or replaces a file that only the current user can read.
pub fn write_private_file(path: &Path, bytes: &[u8]) -> io::Result<File> {
    let mut file = private_file_options().truncate(true).open(path)?;
    file.write_all(bytes)?;
    Ok(file)
}

pub fn create_private_directory(directory: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o700);
    builder.create(directory)
}

#[cfg(test)]
pub mod testing {
    use super::*;

    /// A directory that is deleted when the test ends.
    pub struct TestDirectory(pub PathBuf);

    impl TestDirectory {
        pub fn new() -> Self {
            let path = std::env::temp_dir().join(format!("delidev-test-{}", Uuid::now_v7()));
            fs::create_dir_all(&path).unwrap();
            Self(path)
        }
    }

    impl Drop for TestDirectory {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }
}

#[cfg(test)]
mod tests {
    use serde_json::Map;

    use super::{
        key_store::testing::MemoryKeyStore,
        record::{ConnectionBody, KnownBody, RecordScope},
        testing::TestDirectory,
        *,
    };
    use crate::service::ServiceId;

    fn add_connection(vault: &Vault, name: &str) -> Result<Uuid, VaultError> {
        vault.update(|contents| {
            let id = Uuid::now_v7();
            let body = KnownBody::Connection(ConnectionBody {
                service_id: ServiceId::Sentry,
                display_name: name.to_owned(),
                server: None,
                created_at_ms: 1,
                extra: Map::new(),
            });
            contents.put(id, RecordScope::Synced, body, 1);
            Ok(id)
        })
    }

    fn setup() -> (TestDirectory, Arc<MemoryKeyStore>, Vault) {
        let directory = TestDirectory::new();
        let keys = Arc::new(MemoryKeyStore::default());
        let vault = Vault::new(directory.0.clone(), keys.clone());
        (directory, keys, vault)
    }

    #[test]
    fn reading_an_empty_vault_creates_no_key_and_no_file() {
        let (directory, keys, vault) = setup();

        assert_eq!(vault.state(), VaultState::Ready);

        assert!(vault.read().unwrap().records.is_empty());
        assert!(keys.key.lock().unwrap().is_none());
        assert!(!directory.0.join(VAULT_FILE).exists());
    }

    #[test]
    fn content_and_device_id_persist() {
        let (directory, keys, vault) = setup();
        let id = add_connection(&vault, "one").unwrap();
        let device_id = vault.read().unwrap().device_id;

        let reopened = Vault::new(directory.0.clone(), keys);
        add_connection(&reopened, "two").unwrap();

        let contents = reopened.read().unwrap();
        assert_eq!(contents.device_id, device_id);
        assert_eq!(contents.connections().count(), 2);
        assert!(contents.connection(id).is_some());
        assert!(!directory.0.join(TEMPORARY_FILE).exists());
    }

    #[cfg(unix)]
    #[test]
    fn only_the_user_can_read_the_vault_file() {
        use std::os::unix::fs::PermissionsExt;

        let (directory, _keys, vault) = setup();
        add_connection(&vault, "one").unwrap();

        let mode = fs::metadata(directory.0.join(VAULT_FILE))
            .unwrap()
            .permissions()
            .mode();
        assert_eq!(mode & 0o777, 0o600);
    }

    #[test]
    fn never_overwrites_an_unreadable_vault() {
        let (directory, keys, vault) = setup();
        add_connection(&vault, "one").unwrap();
        let path = directory.0.join(VAULT_FILE);
        let intact = fs::read(&path).unwrap();
        let mut changed = intact.clone();
        changed.truncate(intact.len() / 2);
        let newer = br#"{"format":"delidev-vault","version":2}"#.to_vec();

        for (bytes, error, state) in [
            (changed, VaultError::Damaged, VaultState::Damaged),
            (Vec::new(), VaultError::Damaged, VaultState::Damaged),
            (
                newer,
                VaultError::UnsupportedVersion,
                VaultState::UnsupportedVersion,
            ),
        ] {
            fs::write(&path, &bytes).unwrap();
            assert_eq!(add_connection(&vault, "two"), Err(error));
            assert_eq!(vault.state(), state);
            assert_eq!(fs::read(&path).unwrap(), bytes);
        }

        fs::write(&path, &intact).unwrap();
        *keys.failure.lock().unwrap() = Some(KeyStoreError::Unavailable);
        assert_eq!(vault.state(), VaultState::SecureStorageUnavailable);
        *keys.failure.lock().unwrap() = Some(KeyStoreError::Malformed);
        assert_eq!(vault.state(), VaultState::KeyMissing);
        *keys.failure.lock().unwrap() = None;
        *keys.key.lock().unwrap() = None;
        assert_eq!(add_connection(&vault, "two"), Err(VaultError::KeyMissing));
        assert!(keys.key.lock().unwrap().is_none());
        assert_eq!(fs::read(&path).unwrap(), intact);
    }

    #[test]
    fn reset_keeps_the_unreadable_file_and_refuses_a_readable_vault() {
        let (directory, _keys, vault) = setup();
        add_connection(&vault, "one").unwrap();
        assert_eq!(vault.reset(), Err(VaultError::NotDamaged));

        fs::write(directory.0.join(VAULT_FILE), b"damaged").unwrap();
        vault.reset().unwrap();

        assert_eq!(vault.state(), VaultState::Ready);
        add_connection(&vault, "two").unwrap();
        let kept = fs::read_dir(&directory.0)
            .unwrap()
            .map(|entry| entry.unwrap().path())
            .find(|path| path.to_string_lossy().contains("unreadable"))
            .unwrap();
        assert_eq!(fs::read(kept).unwrap(), b"damaged");
    }

    #[test]
    fn secure_storage_failure_creates_no_vault() {
        let (directory, keys, vault) = setup();
        *keys.failure.lock().unwrap() = Some(KeyStoreError::Unavailable);

        assert_eq!(
            add_connection(&vault, "one"),
            Err(VaultError::SecureStorage)
        );
        assert!(!directory.0.join(VAULT_FILE).exists());
    }

    #[test]
    fn a_failed_change_writes_nothing() {
        let (_directory, _keys, vault) = setup();
        add_connection(&vault, "one").unwrap();

        let result: Result<(), VaultError> = vault.update(|contents| {
            contents.records.clear();
            Err(VaultError::Internal)
        });

        assert_eq!(result, Err(VaultError::Internal));
        assert_eq!(vault.read().unwrap().connections().count(), 1);
    }

    #[test]
    fn concurrent_writers_lose_no_update() {
        let (directory, keys, _vault) = setup();

        std::thread::scope(|scope| {
            for writer in 0..4 {
                let vault = Vault::new(directory.0.clone(), keys.clone());
                scope.spawn(move || {
                    for index in 0..5 {
                        add_connection(&vault, &format!("{writer}-{index}")).unwrap();
                    }
                });
            }
        });

        let vault = Vault::new(directory.0.clone(), keys);
        assert_eq!(vault.read().unwrap().connections().count(), 20);
    }
}
