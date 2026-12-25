// SPDX-License-Identifier: Apache-2.0

//! Settings sync: one encrypted copy of the synced records in the Google Drive
//! of the user. It is off until the user signs in and sets a passphrase.

mod drive;
#[cfg(test)]
mod tests;

use std::{
    sync::{Arc, Mutex, PoisonError},
    time::{Duration, Instant},
};

use serde::Serialize;
use serde_json::Value;
use tokio::time::sleep;
use uuid::Uuid;

use self::drive::{Drive, RemoteFile};
use crate::{
    core::Core,
    error::{CommandError, ErrorCode, Field},
    oauth::Permissions,
    operation::{Operation, log_result},
    relay::Relay,
    secret::Secret,
    sign_in::{Purpose, SignIn},
    vault::{
        VaultError,
        key_store::VaultKey,
        now_ms,
        passphrase::{self, Cost, UnwrapError},
        record::{Contents, Credential, SettingsSyncBody, SyncKeyBody},
    },
};

/// Google recommends these uploads for files with at most 5 MB.
const MAX_COPY_BYTES: usize = 5_000_000;
/// The user can lose the access to a copy only by guessing the passphrase
/// offline, so a short one gives no protection.
const MIN_PASSPHRASE_CHARS: usize = 12;
const MAX_PASSPHRASE_CHARS: usize = 1000;
/// Attempts while other devices write the copy at the same time.
const MAX_ATTEMPTS: usize = 5;

/// How far the user set up settings sync on this device.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum SyncState {
    /// The user did not sign in.
    Off,
    /// The user signed in. `copy_exists` says if the next step is
    /// `sync_set_up` or `sync_unlock`.
    PassphraseNeeded,
    /// The app keeps the vault and the copy equal.
    On,
}

/// Result of the sync commands.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncStatus {
    /// `false` when this build or platform has no Google sign-in.
    pub available: bool,
    pub state: SyncState,
    /// The email address of the Google account.
    pub account: Option<String>,
    /// `null` until the app asked Google Drive.
    pub copy_exists: Option<bool>,
    pub last_synced_at_ms: Option<u64>,
    /// Why the last sync failed.
    pub failure: Option<CommandError>,
}

/// Times of the background task.
#[derive(Debug, Clone, Copy)]
pub struct SyncTiming {
    /// Time after a change, so that several changes need one sync.
    pub settle: Duration,
    /// Time between two syncs, so that the app sees the changes of other
    /// devices.
    pub interval: Duration,
    pub min_delay: Duration,
}

impl Default for SyncTiming {
    fn default() -> Self {
        Self {
            settle: Duration::from_secs(5),
            interval: Duration::from_secs(15 * 60),
            min_delay: Duration::from_secs(60),
        }
    }
}

#[derive(Default)]
struct LastRun {
    copy_exists: Option<bool>,
    failure: Option<CommandError>,
}

struct Inner {
    core: Core,
    relay: Relay,
    cost: Cost,
    timing: SyncTiming,
    /// One sync at a time. It also protects the refresh of the access token.
    gate: tokio::sync::Mutex<()>,
    last: Mutex<LastRun>,
}

#[derive(Clone)]
pub struct SettingsSync(Arc<Inner>);

/// The copy that every device uses, with its content.
struct Copy {
    file: RemoteFile,
    content: Vec<u8>,
}

fn validate_passphrase(passphrase: &Secret) -> Result<(), CommandError> {
    let length = passphrase.expose().chars().count();
    if (MIN_PASSPHRASE_CHARS..=MAX_PASSPHRASE_CHARS).contains(&length) {
        Ok(())
    } else {
        Err(CommandError::invalid(Field::Passphrase))
    }
}

/// The failure of a copy that the key of this device should open.
fn copy_error(error: VaultError) -> CommandError {
    match error {
        VaultError::Damaged => ErrorCode::SyncCopyUnreadable.into(),
        VaultError::UnsupportedVersion => ErrorCode::SyncUnsupportedVersion.into(),
        error => error.into(),
    }
}

impl SettingsSync {
    pub fn new(core: Core, relay: Relay, cost: Cost, timing: SyncTiming) -> Self {
        Self(Arc::new(Inner {
            core,
            relay,
            cost,
            timing,
            gate: tokio::sync::Mutex::default(),
            last: Mutex::default(),
        }))
    }

    fn remember(&self, change: impl FnOnce(&mut LastRun)) {
        change(&mut self.0.last.lock().unwrap_or_else(PoisonError::into_inner));
    }

    async fn settings(&self) -> Result<Option<SettingsSyncBody>, CommandError> {
        self.0
            .core
            .blocking(|core| Ok(core.connections().vault().read()?.settings_sync().cloned()))
            .await
    }

    async fn update<T: Send + 'static>(
        &self,
        change: impl FnOnce(&mut Contents) -> Result<T, CommandError> + Send + 'static,
    ) -> Result<T, CommandError> {
        self.0
            .core
            .blocking(move |core| core.connections().vault().update(change))
            .await
    }

    /// Changes the settings when sync is still on with the same sign-in.
    /// Another app process can sign in to another account at any time, and the
    /// key and the file ID belong to one account.
    async fn change_settings(
        &self,
        grant_id: Uuid,
        change: impl FnOnce(&mut SettingsSyncBody) + Send + 'static,
    ) -> Result<(), CommandError> {
        self.update(move |contents| {
            let mut settings = contents
                .settings_sync()
                .cloned()
                .ok_or(ErrorCode::SyncNotSetUp)?;
            if settings.grant.id != grant_id {
                return Err(ErrorCode::ResourceChanged.into());
            }
            change(&mut settings);
            contents.set_settings_sync(Some(settings), now_ms());
            Ok(())
        })
        .await
    }

    async fn status(&self) -> Result<SyncStatus, CommandError> {
        let settings = self.settings().await?;
        let last = self.0.last.lock().unwrap_or_else(PoisonError::into_inner);
        Ok(SyncStatus {
            available: self.0.core.oauth().supports_settings_sync(),

            state: match &settings {
                None => SyncState::Off,
                Some(SettingsSyncBody { copy: None, .. }) => SyncState::PassphraseNeeded,
                Some(_) => SyncState::On,
            },
            account: settings.as_ref().map(|settings| settings.account.clone()),
            copy_exists: last.copy_exists.filter(|_| settings.is_some()),
            last_synced_at_ms: settings.and_then(|settings| settings.synced_at_ms),
            failure: last.failure,
        })
    }

    /// Runs a command that needs no other sync at the same time, logs its
    /// result and returns the new status.
    async fn command(
        &self,
        operation: Operation,
        work: impl Future<Output = Result<(), CommandError>>,
    ) -> Result<SyncStatus, CommandError> {
        let started = Instant::now();
        let result = {
            let _one_at_a_time = self.0.gate.lock().await;
            work.await
        };
        log_result(operation, None, None, started, &result);
        result?;
        self.remember(|last| last.failure = None);
        self.status().await
    }

    pub async fn read(&self) -> Result<SyncStatus, CommandError> {
        self.status().await
    }

    pub async fn start_sign_in(&self) -> Result<SignIn, CommandError> {
        let started = Instant::now();
        let result = self
            .0
            .core
            .prepare_sign_in(Purpose::SettingsSync, Permissions::READ)
            .await;
        log_result(Operation::SyncSignInStart, None, None, started, &result);
        result
    }

    /// Stores the sign-in and looks for a copy.
    pub async fn finish_sign_in(
        &self,
        id: Uuid,
        completed_text: String,
    ) -> Result<SyncStatus, CommandError> {
        let credential = self
            .0
            .core
            .wait_for_sync_sign_in(id, &completed_text)
            .await?;
        let work = async {
            let Credential::OAuth(grant) = credential else {
                return Err(ErrorCode::Internal.into());
            };
            let drive = self.drive_with(grant.access_token.clone())?;
            let account = drive.account().await?;
            let files = drive.list().await?;
            self.remember(|last| last.copy_exists = Some(!files.is_empty()));
            self.update(move |contents| {
                // The key belongs to the copy in one account.
                let old = contents
                    .settings_sync()
                    .filter(|old| old.account == account)
                    .cloned();
                let settings = SettingsSyncBody {
                    grant,
                    account,
                    copy: old.as_ref().and_then(|old| old.copy.clone()),
                    synced_at_ms: old.and_then(|old| old.synced_at_ms),
                };
                contents.set_settings_sync(Some(settings), now_ms());
                Ok(())
            })
            .await
        };
        self.command(Operation::SyncSignInWait, work).await
    }

    fn drive_with(&self, access_token: Secret) -> Result<Drive, CommandError> {
        Ok(Drive {
            http: self.0.core.http()?.clone(),
            endpoint: self.0.core.endpoints().google.clone(),
            access_token,
        })
    }

    /// Returns the settings and a client with a fresh access token. The caller
    /// holds the gate.
    async fn drive(&self) -> Result<(SettingsSyncBody, Drive), CommandError> {
        let mut settings = self.settings().await?.ok_or(ErrorCode::SyncNotSetUp)?;
        let mut _one_process = None;
        if !settings.grant.is_fresh(now_ms()) {
            _one_process = Some(
                self.0
                    .core
                    .blocking(|core| Ok(core.connections().vault().lock_refresh()?))
                    .await?,
            );
            // Another app process can have refreshed the token in the meantime.
            settings = self.settings().await?.ok_or(ErrorCode::SyncNotSetUp)?;
        }
        if !settings.grant.is_fresh(now_ms()) {
            let provider = self
                .0
                .core
                .oauth()
                .settings_sync()
                .ok_or(ErrorCode::SignInUnavailable)?;
            let grant = provider
                .refresh(self.0.core.http()?, &settings.grant)
                .await?
                .ok_or(ErrorCode::CredentialExpired)?;
            settings.grant = grant.clone();
            self.change_settings(grant.id, move |settings| settings.grant = grant)
                .await?;
        }
        let drive = self.drive_with(settings.grant.access_token.clone())?;
        Ok((settings, drive))
    }

    /// Reads the copy that every device uses.
    async fn read_copy(&self, drive: &Drive) -> Result<Option<Copy>, CommandError> {
        let file = drive.list().await?.into_iter().next();
        self.remember(|last| last.copy_exists = Some(file.is_some()));
        let Some(file) = file else {
            return Ok(None);
        };
        let content = drive.read(&file.id).await?;
        Ok(Some(Copy { file, content }))
    }

    /// Creates the copy with a new passphrase.
    pub async fn set_up(&self, passphrase: Secret) -> Result<SyncStatus, CommandError> {
        let work = async {
            validate_passphrase(&passphrase)?;
            let (settings, drive) = self.drive().await?;
            if !drive.list().await?.is_empty() {
                self.remember(|last| last.copy_exists = Some(true));
                return Err(ErrorCode::SyncCopyExists.into());
            }
            let cost = self.0.cost;
            let (key, wrap, content) = self
                .0
                .core
                .blocking(move |core| {
                    let key = VaultKey::generate().map_err(|_| ErrorCode::Internal)?;
                    let wrap = passphrase::wrap_key(&key, passphrase.expose(), cost)?;
                    let contents = core.connections().vault().read()?;
                    let content = seal(&key, vec![wrap.clone()], &contents)?;
                    Ok((key, wrap, content))
                })
                .await?;
            let created = drive.create(&content).await?;
            self.remember(|last| last.copy_exists = Some(true));
            // Another device can create a copy at the same time. All devices
            // use the oldest one.
            let first = drive.list().await?.into_iter().next();
            if first.is_some_and(|first| first.id != created.id) {
                let _ = drive.delete(&created.id).await;
                return Err(ErrorCode::SyncCopyExists.into());
            }
            self.store_key(settings.grant.id, key, vec![wrap], created.id)
                .await
        };
        self.command(Operation::SyncSetUp, work).await
    }

    async fn store_key(
        &self,
        grant_id: Uuid,
        key: VaultKey,
        key_wraps: Vec<Value>,
        file_id: String,
    ) -> Result<(), CommandError> {
        self.change_settings(grant_id, move |settings| {
            settings.copy = Some(SyncKeyBody {
                file_id,
                key: key.to_secret(),
                key_wraps,
            });
            settings.synced_at_ms = Some(now_ms());
        })
        .await
    }

    /// Opens an existing copy with its passphrase and merges it.
    pub async fn unlock(&self, passphrase: Secret) -> Result<SyncStatus, CommandError> {
        let work = async {
            let (settings, drive) = self.drive().await?;
            let copy = self
                .read_copy(&drive)
                .await?
                .ok_or(ErrorCode::SyncCopyMissing)?;
            let file_id = copy.file.id;
            let (key, key_wraps) = self
                .0
                .core
                .blocking(move |_| {
                    let wraps = passphrase::copy_key_wraps(&copy.content).map_err(copy_error)?;
                    let key =
                        passphrase::unwrap_key(&wraps, passphrase.expose()).map_err(|error| {
                            match error {
                                UnwrapError::WrongPassphrase => ErrorCode::SyncPassphraseWrong,
                                UnwrapError::Unsupported => ErrorCode::SyncUnsupportedVersion,
                            }
                        })?;
                    // The passphrase is right, so another failure means damaged
                    // data.
                    passphrase::open_copy(&key, &copy.content).map_err(copy_error)?;
                    Ok((key, wraps))
                })
                .await?;
            self.store_key(settings.grant.id, key, key_wraps, file_id)
                .await?;
            self.sync_locked().await
        };
        self.command(Operation::SyncUnlock, work).await
    }

    /// Syncs now.
    pub async fn sync(&self) -> Result<SyncStatus, CommandError> {
        let result = self.command(Operation::SyncRun, self.sync_locked()).await;
        if let Err(error) = result {
            self.remember(|last| last.failure = Some(error));
        }
        result
    }

    async fn sync_locked(&self) -> Result<(), CommandError> {
        let (settings, drive) = self.drive().await?;
        let copy = settings.copy.ok_or(ErrorCode::SyncNotSetUp)?;
        let key = VaultKey::from_secret(&copy.key).ok_or(ErrorCode::Internal)?;
        for _ in 0..MAX_ATTEMPTS {
            // Another device can delete the copy. Creating it again would undo
            // that.
            let Some(remote) = self.read_copy(&drive).await? else {
                return Err(ErrorCode::SyncCopyMissing.into());
            };
            let Copy { file, content } = remote;
            let opening_key = key.clone();
            let outgoing = self
                .0
                .core
                .blocking(move |core| {
                    let wraps = passphrase::copy_key_wraps(&content).map_err(copy_error)?;
                    let records =
                        passphrase::open_copy(&opening_key, &content).map_err(copy_error)?;
                    let merged = core.merge_records(records.clone())?;
                    let is_equal = merged.synced_records()
                        == records
                            .into_iter()
                            .map(|record| (record.id, record))
                            .collect();
                    if is_equal {
                        Ok(None)
                    } else {
                        seal(&opening_key, wraps, &merged).map(Some)
                    }
                })
                .await?;
            // The merge can bring notifications of another device.
            self.0.relay.wake();

            if let Some(content) = outgoing {
                if drive.metadata(&file.id).await? != file {
                    // Another device wrote the copy after this one read it.
                    continue;
                }
                drive.replace(&file.id, content).await?;
            }
            return self
                .change_settings(settings.grant.id, move |settings| {
                    settings.synced_at_ms = Some(now_ms());
                    if let Some(copy) = &mut settings.copy {
                        copy.file_id = file.id;
                    }
                })
                .await;
        }
        Err(ErrorCode::SyncConflict.into())
    }

    /// Ends sync on this device. The vault and the copy stay.
    pub async fn turn_off(&self) -> Result<SyncStatus, CommandError> {
        let work = self.update(|contents| {
            contents.set_settings_sync(None, now_ms());
            Ok(())
        });
        self.command(Operation::SyncTurnOff, work).await
    }

    /// Deletes the copy in Google Drive, also when the app cannot read it. The
    /// vault stays on every device. The user confirmed `account`.
    pub async fn delete_copy(&self, account: String) -> Result<SyncStatus, CommandError> {
        let work = async {
            let (settings, drive) = self.drive().await?;
            if settings.account != account {
                return Err(ErrorCode::ResourceChanged.into());
            }
            for file in drive.list().await? {
                match drive.delete(&file.id).await {
                    Err(error) if error.code == ErrorCode::ResourceNotFound => {}
                    result => result?,
                }
            }
            self.remember(|last| last.copy_exists = Some(false));
            self.change_settings(settings.grant.id, |settings| {
                settings.copy = None;
                settings.synced_at_ms = None;
            })
            .await
        };
        self.command(Operation::SyncCopyDelete, work).await
    }

    /// Syncs after the start, after each change and at regular times until the
    /// app ends.
    pub async fn run(self) {
        let Inner { core, timing, .. } = &*self.0;
        let changed = core.connections().vault().synced_change();
        let mut delay = timing.min_delay;
        loop {
            let is_on = self
                .settings()
                .await
                .is_ok_and(|settings| settings.is_some_and(|settings| settings.copy.is_some()));
            let wait = if !is_on {
                timing.interval
            } else if self.sync().await.is_err() {
                let wait = delay;
                delay = (delay * 2).min(timing.interval);
                wait
            } else {
                delay = timing.min_delay;
                timing.interval
            };
            tokio::select! {
                () = sleep(wait) => {}
                () = changed.notified() => sleep(timing.settle).await,
            }
        }
    }
}

fn seal(
    key: &VaultKey,
    key_wraps: Vec<Value>,
    contents: &Contents,
) -> Result<Vec<u8>, CommandError> {
    let records = contents.synced_records().into_values().collect();
    let content = passphrase::seal_copy(key, key_wraps, records)?;
    if content.len() > MAX_COPY_BYTES {
        return Err(ErrorCode::SyncCopyTooLarge.into());
    }
    Ok(content)
}
