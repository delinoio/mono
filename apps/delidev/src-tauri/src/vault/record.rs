// SPDX-License-Identifier: Apache-2.0

//! The decrypted vault content and the rules that merge two copies of it.

use std::{
    cmp::Ordering,
    collections::{BTreeMap, BTreeSet},
};

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use uuid::Uuid;

use crate::{
    connections::Server,
    oauth::Grant,
    relay::{EventSource, RegistrationRecord, RelayAddress},
    secret::Secret,
    service::ServiceId,
};

/// The record with the relay setting. Every device uses the same ID, so that
/// two devices change the same record.
const RELAY_SETTINGS_ID: Uuid = Uuid::from_u128(0x0193_f000_0000_7000_8000_0000_0000_0001);

/// Whether settings sync may copy a record to another device.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum RecordScope {
    Synced,
    /// The record belongs to this installation, for example a Google refresh
    /// token, or the relay device credential with its push token.
    Device,
}

/// One unit of storage, sync and merge.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Record {
    /// UUID v7.
    pub id: Uuid,
    pub scope: RecordScope,
    /// Milliseconds since the Unix epoch of the last change or the deletion.
    pub updated_at_ms: u64,
    /// The installation that made the last change.
    pub device_id: Uuid,
    pub state: RecordState,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "kebab-case")]
pub enum RecordState {
    Live {
        body: RecordBody,
    },
    /// Tombstone. It keeps no content, so a deleted credential leaves the
    /// vault.
    Deleted,
}

/// Content of a live record.
///
/// `Unknown` holds what this app version cannot read, for example a record kind
/// of a newer version. The app keeps such a record unchanged and does not show
/// it, so an old version does not delete the data of a new one.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(untagged)]
pub enum RecordBody {
    Known(KnownBody),
    Unknown(Value),
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "kind", content = "data", rename_all = "kebab-case")]
pub enum KnownBody {
    Connection(ConnectionBody),
    Credential(CredentialBody),
    // The larger bodies are boxed, so that a small record stays small.
    NotificationEndpoint(Box<NotificationEndpointBody>),
    RelaySettings(RelaySettingsBody),
    RelayDevice(Box<RelayDeviceBody>),
    NotificationPreferences(NotificationPreferencesBody),
    SettingsSync(Box<SettingsSyncBody>),
}

impl KnownBody {
    /// The connection that owns the record. A record without its connection has
    /// no use.
    fn owner(&self) -> Option<Uuid> {
        match self {
            Self::Credential(body) => Some(body.connection_id),
            Self::NotificationEndpoint(body) => Some(body.connection_id),
            _ => None,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ConnectionBody {
    pub service_id: ServiceId,
    pub display_name: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub server: Option<Server>,
    pub created_at_ms: u64,
    /// Fields of a newer app version. An update keeps them.
    #[serde(flatten)]
    pub extra: Map<String, Value>,
}

/// The credential of a connection is a separate record. A token refresh on one
/// device therefore does not overwrite a new name from another device, and the
/// two parts can have different scopes.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CredentialBody {
    pub connection_id: Uuid,
    /// The server that the user entered the credential for. The records merge
    /// one at a time, so the connection can get another server than the one
    /// that this credential belongs to.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub server: Option<Server>,
    pub credential: Credential,
}

/// The relay endpoint that starts the notifications of a connection. It is
/// synced, so that every device subscribes to the same endpoint.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NotificationEndpointBody {
    pub connection_id: Uuid,
    /// The relay that has the endpoint.
    pub relay: RelayAddress,
    pub endpoint_id: Uuid,
    pub event_source: EventSource,
    /// Part of the URL that receives the webhooks.
    pub endpoint_secret: Secret,
    /// Lets another device subscribe.
    pub subscription_secret: Secret,
    /// What the app created at the service for this endpoint. The app changes
    /// and deletes nothing else there.
    #[serde(default)]
    pub registrations: Vec<RegistrationRecord>,
    pub created_at_ms: u64,
    /// Fields of a newer app version. An update keeps them.
    #[serde(flatten)]
    pub extra: Map<String, Value>,
}

/// The relay that the user selected in place of the default one. All devices
/// of the user share it, because they share the endpoints.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RelaySettingsBody {
    pub relay: RelayAddress,
}

/// This installation at the relay. It always has the scope `device`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RelayDeviceBody {
    pub relay: RelayAddress,
    pub device_id: Uuid,
    pub credential: Secret,
    /// The last time the relay accepted the credential.
    pub contacted_at_ms: u64,
    /// The push token that the relay has.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub push_token: Option<Secret>,
    /// Endpoints whose events the relay sends to this device.
    #[serde(default)]
    pub subscriptions: BTreeSet<Uuid>,
    /// Endpoints that the relay does not have any more.
    #[serde(default)]
    pub missing: BTreeSet<Uuid>,
}

/// Choices for this device only. The record always has the scope `device`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NotificationPreferencesBody {
    /// Endpoints whose notifications the user turned off on this device.
    #[serde(default)]
    pub muted: BTreeSet<Uuid>,
}

/// Settings sync of this device. The record always has the scope `device`,
/// because the tokens belong to one device and the copy must not contain its
/// own key.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SettingsSyncBody {
    pub grant: Grant,
    /// The email address of the Google account.
    pub account: String,
    /// `None` until the user set or entered the passphrase.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub copy: Option<SyncKeyBody>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub synced_at_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncKeyBody {
    pub file_id: String,
    /// Opens the copy, so that the app does not store the passphrase.
    pub key: Secret,
    pub key_wraps: Vec<Value>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "lowercase")]
pub enum Credential {
    /// A token that the user created at the service.
    Token { token: Secret },
    /// Tokens of a sign-in in the browser. They belong to one device, because a
    /// refresh on one device ends the refresh token of the other ones.
    OAuth(Grant),
}

impl Record {
    pub fn known(&self) -> Option<&KnownBody> {
        match &self.state {
            RecordState::Live {
                body: RecordBody::Known(body),
            } => Some(body),
            _ => None,
        }
    }

    /// Total order of two versions of one record: the latest update wins, then
    /// a deletion wins, then the higher device ID. The serialized content
    /// decides between versions that are still equal, so that every device
    /// selects the same one.
    fn precedence(&self, other: &Self) -> Ordering {
        let deleted = |record: &Self| matches!(record.state, RecordState::Deleted);
        let content = |record: &Self| serde_json::to_string(record).unwrap_or_default();

        self.updated_at_ms
            .cmp(&other.updated_at_ms)
            .then_with(|| deleted(self).cmp(&deleted(other)))
            .then_with(|| self.device_id.cmp(&other.device_id))
            .then_with(|| content(self).cmp(&content(other)))
    }
}

/// Merges two versions of the record with the same ID.
///
/// The result does not depend on the order of the arguments or of several
/// merges, so devices that exchange the same versions reach the same content.
pub fn merge_record(left: Record, right: Record) -> Record {
    debug_assert_eq!(left.id, right.id);

    if left.precedence(&right) == Ordering::Less {
        right
    } else {
        left
    }
}

/// The decrypted content of the vault file.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(
    rename_all = "camelCase",
    from = "StoredContents",
    into = "StoredContents"
)]
pub struct Contents {
    /// ID of this installation. Settings sync must not copy it.
    pub device_id: Uuid,
    pub records: BTreeMap<Uuid, Record>,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct StoredContents {
    device_id: Uuid,
    records: Vec<Record>,
}

impl From<StoredContents> for Contents {
    fn from(stored: StoredContents) -> Self {
        let mut contents = Self {
            device_id: stored.device_id,
            records: BTreeMap::new(),
        };
        for record in stored.records {
            contents.absorb(record);
        }
        contents
    }
}

impl From<Contents> for StoredContents {
    fn from(contents: Contents) -> Self {
        Self {
            device_id: contents.device_id,
            records: contents.records.into_values().collect(),
        }
    }
}

impl Contents {
    pub fn new(device_id: Uuid) -> Self {
        Self {
            device_id,
            records: BTreeMap::new(),
        }
    }

    fn absorb(&mut self, record: Record) {
        let merged = match self.records.remove(&record.id) {
            Some(existing) => merge_record(existing, record),
            None => record,
        };
        self.records.insert(merged.id, merged);
    }

    /// Writes a live record. The update time is later than the previous version
    /// also when the clock went back, because the user changed what they saw.
    pub fn put(&mut self, id: Uuid, scope: RecordScope, body: KnownBody, now_ms: u64) {
        let state = RecordState::Live {
            body: RecordBody::Known(body),
        };
        self.write(id, scope, state, now_ms);
    }

    /// Deletes a record. A synced record leaves a tombstone. A device record
    /// exists nowhere else, so nothing has to remember its deletion.
    pub fn delete(&mut self, id: Uuid, now_ms: u64) {
        match self.records.get(&id).map(|record| record.scope) {
            Some(RecordScope::Synced) => {
                self.write(id, RecordScope::Synced, RecordState::Deleted, now_ms);
            }
            Some(RecordScope::Device) => {
                self.records.remove(&id);
            }
            None => {}
        }
    }

    fn write(&mut self, id: Uuid, scope: RecordScope, state: RecordState, now_ms: u64) {
        let updated_at_ms = self.records.get(&id).map_or(now_ms, |previous| {
            now_ms.max(previous.updated_at_ms.saturating_add(1))
        });
        self.records.insert(
            id,
            Record {
                id,
                scope,
                updated_at_ms,
                device_id: self.device_id,
                state,
            },
        );
    }

    pub fn connection(&self, id: Uuid) -> Option<(&Record, &ConnectionBody)> {
        let record = self.records.get(&id)?;
        match record.known()? {
            KnownBody::Connection(body) => Some((record, body)),
            _ => None,
        }
    }

    pub fn connections(&self) -> impl Iterator<Item = (&Record, &ConnectionBody)> {
        self.records.keys().filter_map(|id| self.connection(*id))
    }

    fn server_of(&self, connection_id: Uuid) -> Option<&Server> {
        self.connection(connection_id)
            .and_then(|(_, body)| body.server.as_ref())
    }

    fn credentials_of(
        &self,
        connection_id: Uuid,
    ) -> impl Iterator<Item = (&Record, &CredentialBody)> {
        self.records
            .values()
            .filter_map(move |record| match record.known()? {
                KnownBody::Credential(body) if body.connection_id == connection_id => {
                    Some((record, body))
                }
                _ => None,
            })
    }

    /// The credential of a connection. A credential of this device wins over a
    /// synced one, then the latest one wins.
    pub fn credential(&self, connection_id: Uuid) -> Option<&Credential> {
        self.credential_record(connection_id)
            .map(|(_, body)| &body.credential)
    }

    /// Changes when the user replaces the credential, so that a request that
    /// started with an older credential can detect it. A token refresh does not
    /// change it.
    pub fn credential_revision(&self, connection_id: Uuid) -> Option<(Uuid, u64)> {
        self.credential_record(connection_id)
            .map(|(record, body)| match &body.credential {
                Credential::Token { .. } => (record.id, record.updated_at_ms),
                Credential::OAuth(grant) => (grant.id, 0),
            })
    }

    /// Skips a credential for another server than the current one, because a
    /// request would send it to the wrong server.
    fn credential_record(&self, connection_id: Uuid) -> Option<(&Record, &CredentialBody)> {
        let server = self.server_of(connection_id);
        self.credentials_of(connection_id)
            .filter(|(_, body)| body.server.as_ref() == server)
            .max_by_key(|(record, _)| {
                (
                    record.scope == RecordScope::Device,
                    record.updated_at_ms,
                    record.id,
                )
            })
    }

    /// Replaces the credential of a connection.
    ///
    /// A credential of this device hides a synced one and does not delete it,
    /// because other devices still use it.
    pub fn set_credential(
        &mut self,
        connection_id: Uuid,
        scope: RecordScope,
        credential: Credential,
        now_ms: u64,
    ) {
        let existing: Vec<_> = self
            .credentials_of(connection_id)
            .map(|(record, _)| (record.id, record.scope))
            .collect();
        let reused = existing
            .iter()
            .find(|(_, existing_scope)| *existing_scope == scope)
            .map(|(id, _)| *id);
        for (id, _) in existing {
            if Some(id) != reused && scope == RecordScope::Synced {
                self.delete(id, now_ms);
            }
        }

        let body = KnownBody::Credential(CredentialBody {
            connection_id,
            server: self.server_of(connection_id).cloned(),
            credential,
        });
        self.put(reused.unwrap_or_else(Uuid::now_v7), scope, body, now_ms);
    }

    /// Deletes a connection together with the records that it owns.
    pub fn delete_connection(&mut self, connection_id: Uuid, now_ms: u64) {
        let owned: Vec<_> = self
            .records
            .values()
            .filter(|record| record.known().and_then(KnownBody::owner) == Some(connection_id))
            .map(|record| record.id)
            .collect();
        for id in owned {
            self.delete(id, now_ms);
        }
        self.delete(connection_id, now_ms);
    }

    /// The notification endpoints with the IDs of their records, the latest one
    /// first. A connection can have two when two devices created one at the
    /// same time.
    pub fn endpoints(&self) -> Vec<(Uuid, &NotificationEndpointBody)> {
        let mut endpoints: Vec<_> = self
            .records
            .values()
            .filter_map(|record| match record.known()? {
                KnownBody::NotificationEndpoint(body)
                    if self.connection(body.connection_id).is_some() =>
                {
                    Some((record.id, body.as_ref()))
                }
                _ => None,
            })
            .collect();
        endpoints.reverse();
        endpoints
    }

    /// The relay that the user selected.
    pub fn relay_settings(&self) -> Option<&RelaySettingsBody> {
        match self.records.get(&RELAY_SETTINGS_ID)?.known()? {
            KnownBody::RelaySettings(body) => Some(body),
            _ => None,
        }
    }

    /// `None` selects the default relay again.
    pub fn set_relay_settings(&mut self, settings: Option<RelaySettingsBody>, now_ms: u64) {
        match settings {
            Some(body) => self.put(
                RELAY_SETTINGS_ID,
                RecordScope::Synced,
                KnownBody::RelaySettings(body),
                now_ms,
            ),
            None if self.relay_settings().is_some() => self.delete(RELAY_SETTINGS_ID, now_ms),
            None => {}
        }
    }

    fn relay_device_record(&self) -> Option<(Uuid, &RelayDeviceBody)> {
        self.records
            .values()
            .find_map(|record| match record.known()? {
                KnownBody::RelayDevice(body) if record.scope == RecordScope::Device => {
                    Some((record.id, body.as_ref()))
                }
                _ => None,
            })
    }

    /// This installation at the relay.
    pub fn relay_device(&self) -> Option<&RelayDeviceBody> {
        self.relay_device_record().map(|(_, body)| body)
    }

    /// `None` forgets the installation.
    pub fn set_relay_device(&mut self, device: Option<RelayDeviceBody>, now_ms: u64) {
        let existing = self.relay_device_record().map(|(id, _)| id);
        match (device, existing) {
            (Some(body), existing) => self.put(
                existing.unwrap_or_else(Uuid::now_v7),
                RecordScope::Device,
                KnownBody::RelayDevice(Box::new(body)),
                now_ms,
            ),
            (None, Some(id)) => self.delete(id, now_ms),
            (None, None) => {}
        }
    }

    /// The records that settings sync may copy to another device.
    pub fn synced_records(&self) -> BTreeMap<Uuid, Record> {
        self.records
            .iter()
            .filter(|(_, record)| record.scope == RecordScope::Synced)
            .map(|(id, record)| (*id, record.clone()))
            .collect()
    }

    fn settings_sync_record(&self) -> Option<(Uuid, &SettingsSyncBody)> {
        self.records
            .values()
            .find_map(|record| match record.known()? {
                KnownBody::SettingsSync(body) if record.scope == RecordScope::Device => {
                    Some((record.id, body.as_ref()))
                }
                _ => None,
            })
    }

    pub fn settings_sync(&self) -> Option<&SettingsSyncBody> {
        self.settings_sync_record().map(|(_, body)| body)
    }

    /// `None` turns settings sync off on this device.
    pub fn set_settings_sync(&mut self, settings: Option<SettingsSyncBody>, now_ms: u64) {
        let existing = self.settings_sync_record().map(|(id, _)| id);
        match (settings, existing) {
            (Some(body), existing) => self.put(
                existing.unwrap_or_else(Uuid::now_v7),
                RecordScope::Device,
                KnownBody::SettingsSync(Box::new(body)),
                now_ms,
            ),
            (None, Some(id)) => self.delete(id, now_ms),
            (None, None) => {}
        }
    }

    fn preferences_record(&self) -> Option<(Uuid, &NotificationPreferencesBody)> {
        self.records
            .values()
            .find_map(|record| match record.known()? {
                KnownBody::NotificationPreferences(body) if record.scope == RecordScope::Device => {
                    Some((record.id, body))
                }
                _ => None,
            })
    }

    /// Endpoints whose notifications the user turned off on this device.
    pub fn muted(&self) -> BTreeSet<Uuid> {
        self.preferences_record()
            .map(|(_, body)| body.muted.clone())
            .unwrap_or_default()
    }

    pub fn set_muted(&mut self, endpoint_id: Uuid, muted: bool, now_ms: u64) {
        let existing = self.preferences_record();
        let id = existing.map(|(id, _)| id);
        let mut body = existing.map(|(_, body)| body.clone()).unwrap_or_default();
        let before = body.muted.clone();
        if muted {
            body.muted.insert(endpoint_id);
        } else {
            body.muted.remove(&endpoint_id);
        }
        // Another device can delete an endpoint that this device muted.
        let existing: BTreeSet<_> = self
            .endpoints()
            .iter()
            .map(|(_, endpoint)| endpoint.endpoint_id)
            .collect();
        body.muted.retain(|id| existing.contains(id));
        if body.muted != before {
            self.put(
                id.unwrap_or_else(Uuid::now_v7),
                RecordScope::Device,
                KnownBody::NotificationPreferences(body),
                now_ms,
            );
        }
    }

    /// Merges the records of a remote copy into this vault, one at a time.
    ///
    /// Records of a device never cross to another one, so the merge ignores
    /// device records of the remote copy. A credential or a notification
    /// endpoint whose connection was deleted on another device is deleted too.
    pub fn merge(&mut self, remote: impl IntoIterator<Item = Record>) {
        for record in remote {
            let local_is_device = self
                .records
                .get(&record.id)
                .is_some_and(|local| local.scope == RecordScope::Device);
            if record.scope == RecordScope::Synced && !local_is_device {
                self.absorb(record);
            }
        }
        self.delete_orphans();
    }

    /// The tombstone keeps the later of the two update times and the device of
    /// the orphan. A deletion wins over live content with the same time, so
    /// every device computes the same tombstone.
    fn delete_orphans(&mut self) {
        let orphans: Vec<_> = self
            .records
            .values()
            .filter_map(|record| {
                let connection = self.records.get(&record.known()?.owner()?)?;
                matches!(connection.state, RecordState::Deleted)
                    .then_some((record.id, connection.updated_at_ms))
            })
            .collect();

        for (id, deleted_at_ms) in orphans {
            let Some(mut record) = self.records.remove(&id) else {
                continue;
            };
            if record.scope == RecordScope::Synced {
                record.updated_at_ms = record.updated_at_ms.max(deleted_at_ms);
                record.state = RecordState::Deleted;
                self.records.insert(id, record);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn id(value: u128) -> Uuid {
        Uuid::from_u128(value)
    }

    fn connection(name: &str) -> KnownBody {
        KnownBody::Connection(ConnectionBody {
            service_id: ServiceId::Sentry,
            display_name: name.to_owned(),
            server: None,
            created_at_ms: 1,
            extra: Map::new(),
        })
    }

    fn token(value: &str) -> Credential {
        Credential::Token {
            token: Secret::new(value),
        }
    }

    fn live(updated_at_ms: u64, device: u128, name: &str) -> Record {
        Record {
            id: id(1),
            scope: RecordScope::Synced,
            updated_at_ms,
            device_id: id(device),
            state: RecordState::Live {
                body: RecordBody::Known(connection(name)),
            },
        }
    }

    fn tombstone(updated_at_ms: u64, device: u128) -> Record {
        Record {
            state: RecordState::Deleted,
            ..live(updated_at_ms, device, "")
        }
    }

    #[test]
    fn merge_selects_the_same_winner_in_every_order() {
        // From the lowest to the highest precedence.
        let versions = [
            live(1, 9, "old"),
            live(2, 1, "a"),
            live(2, 1, "b"),
            live(2, 2, "a"),
            tombstone(2, 1),
            live(3, 1, "restored"),
        ];

        for (low, lower) in versions.iter().enumerate() {
            for higher in &versions[low..] {
                assert_eq!(&merge_record(lower.clone(), higher.clone()), higher);
                assert_eq!(&merge_record(higher.clone(), lower.clone()), higher);
            }
        }
    }

    #[test]
    fn deletion_leaves_a_tombstone_without_content() {
        let mut contents = Contents::new(id(100));
        contents.put(id(1), RecordScope::Synced, connection("secret name"), 10);
        contents.set_credential(id(1), RecordScope::Synced, token("secret-token"), 10);

        contents.delete_connection(id(1), 11);

        assert_eq!(contents.connections().count(), 0);
        assert_eq!(contents.records.len(), 2);
        let json = serde_json::to_string(&contents).unwrap();
        assert!(!json.contains("secret"), "{json}");
    }

    #[test]
    fn stale_remote_copy_does_not_restore_a_deleted_connection() {
        let mut contents = Contents::new(id(100));
        contents.put(id(1), RecordScope::Synced, connection("one"), 10);
        let stale = contents.records.clone();
        contents.delete_connection(id(1), 11);

        contents.merge(stale.into_values());

        assert_eq!(contents.connections().count(), 0);
    }

    #[test]
    fn local_change_wins_over_the_seen_version_after_a_clock_rollback() {
        let mut contents = Contents::new(id(100));
        contents.put(id(1), RecordScope::Synced, connection("one"), 50);
        contents.put(id(1), RecordScope::Synced, connection("two"), 10);

        let (record, body) = contents.connection(id(1)).unwrap();
        assert_eq!(record.updated_at_ms, 51);
        assert_eq!(body.display_name, "two");
    }

    #[test]
    fn devices_converge_after_concurrent_changes() {
        let mut first = Contents::new(id(100));
        first.put(id(1), RecordScope::Synced, connection("one"), 10);
        first.set_credential(id(1), RecordScope::Synced, token("old"), 10);
        let mut second = Contents::new(id(200));
        second.merge(first.records.clone().into_values());

        first.delete_connection(id(1), 20);
        second.set_credential(id(1), RecordScope::Synced, token("rotated"), 30);
        let (from_first, from_second) = (first.records.clone(), second.records.clone());
        first.merge(from_second.into_values());
        second.merge(from_first.into_values());

        assert_eq!(first.records, second.records);
        assert!(first.credential(id(1)).is_none());
        let json = serde_json::to_string(&first).unwrap();
        assert!(!json.contains("rotated"), "{json}");
    }

    #[test]
    fn device_records_do_not_cross_devices() {
        let mut first = Contents::new(id(100));
        first.put(id(1), RecordScope::Synced, connection("one"), 10);
        first.set_credential(id(1), RecordScope::Device, token("only-here"), 10);
        let mut second = Contents::new(id(200));

        second.merge(first.records.clone().into_values());

        assert_eq!(second.connections().count(), 1);
        assert!(second.credential(id(1)).is_none());
        assert_eq!(second.device_id, id(200));
    }

    fn endpoint(connection: u128, endpoint: u128) -> KnownBody {
        KnownBody::NotificationEndpoint(Box::new(NotificationEndpointBody {
            connection_id: id(connection),
            relay: RelayAddress {
                url: "https://relay.test/".parse().unwrap(),
                accept_insecure_http: false,
            },
            endpoint_id: id(endpoint),
            event_source: EventSource::Webhook,
            endpoint_secret: Secret::new("endpoint-secret"),
            subscription_secret: Secret::new("subscription-secret"),
            registrations: Vec::new(),
            created_at_ms: 1,
            extra: Map::new(),
        }))
    }

    #[test]
    fn a_notification_endpoint_ends_with_its_connection() {
        let mut first = Contents::new(id(100));
        first.put(id(1), RecordScope::Synced, connection("one"), 10);
        first.put(id(2), RecordScope::Synced, endpoint(1, 50), 10);
        first.set_muted(id(50), true, 10);
        let mut second = Contents::new(id(200));
        second.merge(first.records.clone().into_values());
        assert_eq!(second.endpoints().len(), 1);
        assert!(second.muted().is_empty());

        first.delete_connection(id(1), 20);
        second.put(id(3), RecordScope::Synced, endpoint(1, 51), 30);
        second.merge(first.records.clone().into_values());
        first.merge(second.records.clone().into_values());

        for contents in [first, second] {
            assert!(contents.endpoints().is_empty());
            let json = serde_json::to_string(&contents).unwrap();
            assert!(!json.contains("secret"), "{json}");
        }
    }

    #[test]
    fn devices_share_the_relay_setting() {
        let settings = |url: &str| RelaySettingsBody {
            relay: RelayAddress {
                url: url.parse().unwrap(),
                accept_insecure_http: false,
            },
        };
        let mut first = Contents::new(id(100));
        first.set_relay_settings(Some(settings("https://one.test/")), 10);
        let mut second = Contents::new(id(200));
        second.set_relay_settings(Some(settings("https://two.test/")), 20);

        first.merge(second.records.clone().into_values());
        assert_eq!(first.relay_settings(), Some(&settings("https://two.test/")));
        first.set_relay_settings(None, 30);
        second.merge(first.records.clone().into_values());
        assert_eq!(second.relay_settings(), None);
        second.set_relay_settings(Some(settings("https://three.test/")), 40);
        assert!(second.relay_settings().is_some());
    }

    #[test]
    fn a_device_credential_hides_the_synced_one_until_the_next_replacement() {
        let mut contents = Contents::new(id(100));
        contents.set_credential(id(1), RecordScope::Synced, token("synced"), 10);
        contents.set_credential(id(1), RecordScope::Device, token("device"), 9);

        assert_eq!(contents.credentials_of(id(1)).count(), 2);
        assert_eq!(contents.credential(id(1)), Some(&token("device")));

        contents.set_credential(id(1), RecordScope::Synced, token("new"), 12);

        assert_eq!(contents.credentials_of(id(1)).count(), 1);
        assert_eq!(contents.credential(id(1)), Some(&token("new")));
    }

    #[test]
    fn unknown_records_and_fields_survive_a_round_trip() {
        let stored = serde_json::json!({
            "deviceId": id(100),
            "records": [
                {
                    "id": id(1),
                    "scope": "synced",
                    "updatedAtMs": 5,
                    "deviceId": id(200),
                    "state": {
                        "status": "live",
                        "body": {
                            "kind": "connection",
                            "data": {
                                "serviceId": "sentry",
                                "displayName": "one",
                                "createdAtMs": 1,
                                "color": "red",
                            },
                        },
                    },
                },
                {
                    "id": id(2),
                    "scope": "synced",
                    "updatedAtMs": 5,
                    "deviceId": id(200),
                    "state": {
                        "status": "live",
                        "body": { "kind": "future", "data": [1, 2] },
                    },
                },
            ],
        });

        let contents: Contents = serde_json::from_value(stored.clone()).unwrap();

        assert_eq!(contents.connections().count(), 1);
        assert_eq!(serde_json::to_value(contents).unwrap(), stored);
    }
}
