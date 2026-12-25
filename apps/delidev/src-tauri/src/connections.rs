// SPDX-License-Identifier: Apache-2.0

//! Creates, reads, changes and deletes the connections of the vault.

use std::sync::Arc;

use serde::{Deserialize, Serialize};
use serde_json::Map;
use url::Url;
use uuid::Uuid;

use crate::{
    error::{CommandError, ErrorCode, Field},
    oauth::Access,
    secret::Secret,
    service::{ServerRequirement, ServiceId, SignInMethod},
    vault::{
        Vault, now_ms,
        record::{ConnectionBody, Contents, Credential, KnownBody, Record, RecordScope},
    },
};

const MAX_DISPLAY_NAME_CHARS: usize = 80;
const MAX_TOKEN_BYTES: usize = 8 * 1024;

/// The server of a connection in the vault and in the results of the commands.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(
    tag = "type",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase"
)]
pub enum Server {
    /// A region of the hosted service.
    Region { region: Region },
    /// A server that the user names.
    Url {
        url: Url,
        /// The user accepted the warning that HTTP does not protect the
        /// credential. Always `false` for an HTTPS URL.
        #[serde(default)]
        accept_insecure_http: bool,
    },
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Region {
    Us,
    Eu,
}

/// A server that the user enters. The URL is text here, so that the app reports
/// an unusable one as an error of the argument.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(
    tag = "type",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase"
)]
pub enum ServerInput {
    Region {
        region: Region,
    },
    Url {
        url: String,
        #[serde(default)]
        accept_insecure_http: bool,
    },
}

impl ServerInput {
    /// Checks a URL from the user and removes the parts that do not matter.
    pub fn validated(self) -> Result<Server, CommandError> {
        let (url, accept_insecure_http) = match self {
            Self::Region { region } => return Ok(Server::Region { region }),
            Self::Url {
                url,
                accept_insecure_http,
            } => (url, accept_insecure_http),
        };
        let mut url = Url::parse(url.trim()).map_err(|_| CommandError::invalid(Field::Server))?;
        let has_unusable_part = !url.has_host()
            || !url.username().is_empty()
            || url.password().is_some()
            || url.query().is_some()
            || url.fragment().is_some();
        if has_unusable_part {
            return Err(CommandError::invalid(Field::Server));
        }
        let accept_insecure_http = match url.scheme() {
            "https" => false,
            "http" if accept_insecure_http => true,
            "http" => return Err(ErrorCode::InsecureHttpNotAccepted.into()),
            _ => return Err(CommandError::invalid(Field::Server)),
        };
        // One trailing slash, so that relative API paths keep a path prefix.
        let path = format!("{}/", url.path().trim_end_matches('/'));
        url.set_path(&path);

        Ok(Server::Url {
            url,
            accept_insecure_http,
        })
    }
}

/// A credential that the user enters.
#[derive(Debug, Clone, Deserialize)]
#[serde(tag = "type", rename_all = "kebab-case")]
pub enum CredentialInput {
    Token { token: Secret },
}

impl CredentialInput {
    fn validated(self, service: ServiceId) -> Result<Credential, CommandError> {
        let Self::Token { token } = self;
        let token = token.expose().trim();
        let usable = !token.is_empty()
            && token.len() <= MAX_TOKEN_BYTES
            && token.bytes().all(|byte| byte.is_ascii_graphic());
        if !usable || !service.accepts_token() {
            return Err(CommandError::invalid(Field::Credential));
        }
        Ok(Credential::Token {
            token: Secret::new(token),
        })
    }
}

/// Arguments of `connection_create`.
#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NewConnection {
    pub service_id: ServiceId,
    pub display_name: String,
    #[serde(default)]
    pub server: Option<ServerInput>,
    pub credential: CredentialInput,
}

/// Arguments of `connection_update`. An absent field stays unchanged.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ConnectionChanges {
    pub display_name: Option<String>,
    pub server: Option<ServerInput>,
    pub credential: Option<CredentialInput>,
}

/// The connection that a sign-in in the browser creates or repairs.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(untagged, rename_all_fields = "camelCase")]
pub enum SignInConnection {
    Existing {
        connection_id: Uuid,
    },
    New {
        service_id: ServiceId,
        display_name: String,
        #[serde(default)]
        server: Option<ServerInput>,
    },
}

/// Whether this device can use a connection.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum CredentialState {
    Stored,
    /// The user must sign in on this device, for example after settings sync
    /// brought a connection without its device credential.
    Missing,
}

/// A connection without its credential. This is the only form that commands
/// return.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Connection {
    pub id: Uuid,
    pub service_id: ServiceId,
    pub display_name: String,
    pub server: Option<Server>,
    pub credential_state: CredentialState,
    pub sign_in_method: Option<SignInMethod>,
    /// The access that the user selected for a sign-in in the browser. The app
    /// does not know the access of a token.
    pub access: Option<Access>,
    /// Whether a sign-in in the browser can register notifications. `null` for
    /// a token.
    pub notification_access: Option<bool>,
    /// Changes when the user or a sync replaces the credential. The frontend
    /// only compares it, and then forgets the data of the old credential.
    pub credential_revision: Option<String>,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

impl Connection {
    fn new(contents: &Contents, record: &Record, body: &ConnectionBody) -> Self {
        let credential = contents.credential(record.id);
        Self {
            id: record.id,
            service_id: body.service_id,
            display_name: body.display_name.clone(),
            server: body.server.clone(),
            credential_state: match credential {
                Some(_) => CredentialState::Stored,
                None => CredentialState::Missing,
            },
            sign_in_method: credential.map(|credential| match credential {
                Credential::Token { .. } => SignInMethod::Token,
                Credential::OAuth(_) if body.service_id == ServiceId::Sentry => {
                    SignInMethod::DeviceAuthorization
                }
                Credential::OAuth(_) => SignInMethod::Browser,
            }),
            access: match credential {
                Some(Credential::OAuth(grant)) => Some(grant.access),
                _ => None,
            },
            notification_access: match credential {
                Some(Credential::OAuth(grant)) => Some(grant.notifications),
                _ => None,
            },
            credential_revision: contents
                .credential_revision(record.id)
                .map(|(id, version)| format!("{id}/{version}")),
            created_at_ms: body.created_at_ms,
            updated_at_ms: record.updated_at_ms,
        }
    }

    fn find(contents: &Contents, id: Uuid) -> Result<Self, CommandError> {
        contents
            .connection(id)
            .map(|(record, body)| Self::new(contents, record, body))
            .ok_or_else(|| ErrorCode::ConnectionNotFound.into())
    }
}

fn valid_display_name(name: &str) -> Result<String, CommandError> {
    let name = name.trim();
    let length = name.chars().count();
    if length == 0 || length > MAX_DISPLAY_NAME_CHARS || name.chars().any(char::is_control) {
        return Err(CommandError::invalid(Field::DisplayName));
    }
    Ok(name.to_owned())
}

fn valid_server(
    service: ServiceId,
    server: Option<ServerInput>,
) -> Result<Option<Server>, CommandError> {
    match (service.server_requirement(), server) {
        (ServerRequirement::None, None) => Ok(None),
        (ServerRequirement::Region, Some(server @ ServerInput::Region { .. }))
        | (ServerRequirement::Url, Some(server @ ServerInput::Url { .. }))
        | (ServerRequirement::RegionOrUrl, Some(server)) => server.validated().map(Some),
        _ => Err(CommandError::invalid(Field::Server)),
    }
}

/// The connection part of the app core. Every method blocks on file and secure
/// storage access.
#[derive(Clone)]
pub struct Connections {
    vault: Arc<Vault>,
}

impl Connections {
    pub fn new(vault: Arc<Vault>) -> Self {
        Self { vault }
    }

    pub fn vault(&self) -> &Arc<Vault> {
        &self.vault
    }

    /// Connections in the order of their creation, because the IDs are UUID v7.
    pub fn list(&self) -> Result<Vec<Connection>, CommandError> {
        let contents = self.vault.read()?;
        Ok(contents
            .connections()
            .map(|(record, body)| Connection::new(&contents, record, body))
            .collect())
    }

    pub fn create(&self, input: NewConnection) -> Result<Connection, CommandError> {
        let service_id = input.service_id;
        let display_name = valid_display_name(&input.display_name)?;
        let server = valid_server(service_id, input.server)?;
        let credential = input.credential.validated(service_id)?;

        self.vault.update(|contents| {
            let id = Uuid::now_v7();
            let now = now_ms();
            let body = ConnectionBody {
                service_id,
                display_name,
                server,
                created_at_ms: now,
                extra: Map::new(),
            };
            contents.put(id, RecordScope::Synced, KnownBody::Connection(body), now);
            contents.set_credential(id, RecordScope::Synced, credential, now);
            Connection::find(contents, id)
        })
    }

    pub fn update(&self, id: Uuid, changes: ConnectionChanges) -> Result<Connection, CommandError> {
        self.vault.update(|contents| {
            let (_, existing) = contents
                .connection(id)
                .ok_or(ErrorCode::ConnectionNotFound)?;
            let mut body = existing.clone();
            let credential = changes
                .credential
                .map(|credential| credential.validated(body.service_id))
                .transpose()?;
            if let Some(name) = &changes.display_name {
                body.display_name = valid_display_name(name)?;
            }
            if changes.server.is_some() {
                let server = valid_server(body.service_id, changes.server)?;
                // Otherwise a request could send the stored credential to any
                // server that the frontend names.
                if server != body.server && credential.is_none() {
                    return Err(ErrorCode::CredentialRequired.into());
                }
                body.server = server;
            }

            let changed = body != *existing;
            let now = now_ms();
            // A new version of an unchanged record would win over a rename on
            // another device when the devices merge their vaults.
            if changed {
                contents.put(id, RecordScope::Synced, KnownBody::Connection(body), now);
            }
            if let Some(credential) = credential {
                contents.set_credential(id, RecordScope::Synced, credential, now);
            }
            Connection::find(contents, id)
        })
    }

    /// Checks the connection of a sign-in before the user opens the browser.
    pub fn sign_in_service(&self, target: &SignInConnection) -> Result<ServiceId, CommandError> {
        match target {
            SignInConnection::New {
                service_id,
                display_name,
                server,
            } => {
                valid_display_name(display_name)?;
                valid_server(*service_id, server.clone())?;
                Ok(*service_id)
            }
            SignInConnection::Existing { connection_id } => {
                Ok(Connection::find(&self.vault.read()?, *connection_id)?.service_id)
            }
        }
    }

    /// Stores the result of a sign-in on this device.
    pub fn save_sign_in(
        &self,
        target: SignInConnection,
        credential: Credential,
    ) -> Result<Connection, CommandError> {
        self.vault.update(|contents| {
            let now = now_ms();
            let id = match target {
                SignInConnection::Existing { connection_id } => {
                    Connection::find(contents, connection_id)?;
                    connection_id
                }
                SignInConnection::New {
                    service_id,
                    display_name,
                    server,
                } => {
                    let id = Uuid::now_v7();
                    let body = ConnectionBody {
                        service_id,
                        display_name: valid_display_name(&display_name)?,
                        server: valid_server(service_id, server)?,
                        created_at_ms: now,
                        extra: Map::new(),
                    };
                    contents.put(id, RecordScope::Synced, KnownBody::Connection(body), now);
                    id
                }
            };
            contents.set_credential(id, RecordScope::Device, credential, now);
            Connection::find(contents, id)
        })
    }

    pub fn delete(&self, id: Uuid) -> Result<Connection, CommandError> {
        self.vault.update(|contents| {
            let deleted = Connection::find(contents, id)?;
            contents.delete_connection(id, now_ms());
            Ok(deleted)
        })
    }
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::vault::{key_store::testing::MemoryKeyStore, testing::TestDirectory};

    fn setup() -> (TestDirectory, Connections) {
        let directory = TestDirectory::new();
        let vault = Vault::new(directory.0.clone(), Arc::new(MemoryKeyStore::default()));
        (directory, Connections::new(Arc::new(vault)))
    }

    fn input(value: serde_json::Value) -> NewConnection {
        serde_json::from_value(value).unwrap()
    }

    fn grafana(url: &str, accept_insecure_http: bool) -> NewConnection {
        input(json!({
            "serviceId": "grafana",
            "displayName": " Home ",
            "server": {
                "type": "url",
                "url": url,
                "acceptInsecureHttp": accept_insecure_http,
            },
            "credential": { "type": "token", "token": " secret-token\n" },
        }))
    }

    fn stored_token(connections: &Connections, id: Uuid) -> String {
        let contents = connections.vault.read().unwrap();
        let Some(Credential::Token { token }) = contents.credential(id) else {
            panic!("the connection has no token");
        };
        token.expose().to_owned()
    }

    #[test]
    fn results_contain_no_credential() {
        let (_directory, connections) = setup();

        let created = connections
            .create(grafana("https://example.test/grafana", true))
            .unwrap();

        assert_eq!(connections.list().unwrap(), vec![created.clone()]);
        assert_eq!(stored_token(&connections, created.id), "secret-token");
        assert_eq!(
            serde_json::to_value(&created).unwrap(),
            json!({
                "id": created.id,
                "serviceId": "grafana",
                "displayName": "Home",
                "server": {
                    "type": "url",
                    "url": "https://example.test/grafana/",
                    "acceptInsecureHttp": false,
                },
                "credentialState": "stored",
                "signInMethod": "token",
                "access": null,
                "notificationAccess": null,
                "credentialRevision": created.credential_revision,
                "createdAtMs": created.created_at_ms,
                "updatedAtMs": created.updated_at_ms,
            })
        );
        assert_eq!(created.id.get_version_num(), 7);
    }

    #[test]
    fn http_needs_an_accepted_warning() {
        let (_directory, connections) = setup();

        assert_eq!(
            connections.create(grafana("http://10.0.0.2:3000", false)),
            Err(ErrorCode::InsecureHttpNotAccepted.into())
        );
        assert!(
            connections
                .create(grafana("http://10.0.0.2:3000", true))
                .is_ok()
        );
    }

    #[test]
    fn rejects_unusable_servers() {
        let (_directory, connections) = setup();

        for url in [
            "ftp://example.test",
            "https://user@example.test",
            "https://example.test/?a=1",
            "https://example.test/#a",
            "data:text/plain,hi",
            "example.test",
            "",
        ] {
            assert_eq!(
                connections.create(grafana(url, true)),
                Err(CommandError::invalid(Field::Server)),
                "{url}"
            );
        }

        // Sentry needs a region, Grafana has none, and Cloudflare has one fixed
        // address.
        let region = json!({ "type": "region", "region": "eu" });
        let url = json!({ "type": "url", "url": "https://example.test" });
        for (service, server) in [
            ("sentry", json!(null)),
            ("sentry", url),
            ("grafana", region.clone()),
            ("cloudflare", region),
        ] {
            let unusable = input(json!({
                "serviceId": service,
                "displayName": "x",
                "server": server,
                "credential": { "type": "token", "token": "t" },
            }));
            assert_eq!(
                connections.create(unusable),
                Err(CommandError::invalid(Field::Server)),
                "{service}"
            );
        }
        assert!(connections.list().unwrap().is_empty());
    }

    #[test]
    fn rejects_unusable_names_and_credentials() {
        let (_directory, connections) = setup();
        let create = |service: &str, name: &str, token: &str| {
            connections.create(input(json!({
                "serviceId": service,
                "displayName": name,
                "credential": { "type": "token", "token": token },
            })))
        };

        for name in ["", "  ", "a\nb", &"x".repeat(MAX_DISPLAY_NAME_CHARS + 1)] {
            assert_eq!(
                create("supabase", name, "t"),
                Err(CommandError::invalid(Field::DisplayName))
            );
        }
        for token in ["", " ", "a b", "a\r\nX-Header: 1", "é"] {
            assert_eq!(
                create("supabase", "x", token),
                Err(CommandError::invalid(Field::Credential))
            );
        }
        // Google services accept only a Google sign-in.
        assert_eq!(
            create("firebase", "x", "t"),
            Err(CommandError::invalid(Field::Credential))
        );
    }

    #[test]
    fn a_new_server_needs_a_new_credential() {
        let (_directory, connections) = setup();
        let created = connections
            .create(grafana("https://one.test", false))
            .unwrap();
        let server = json!({ "type": "url", "url": "https://two.test" });

        let without_credential = serde_json::from_value(json!({ "server": server })).unwrap();
        assert_eq!(
            connections.update(created.id, without_credential),
            Err(ErrorCode::CredentialRequired.into())
        );
        let with_credential = serde_json::from_value(json!({
            "server": server,
            "credential": { "type": "token", "token": "new" },
        }))
        .unwrap();
        let updated = connections.update(created.id, with_credential).unwrap();

        assert_eq!(
            serde_json::to_value(updated.server).unwrap()["url"],
            "https://two.test/"
        );
        assert_eq!(stored_token(&connections, created.id), "new");
    }

    #[test]
    fn a_new_credential_keeps_a_rename_of_another_device() {
        let (_directory, connections) = setup();
        let created = connections
            .create(grafana("https://one.test", false))
            .unwrap();
        // The other device has a copy of the vault and renames the connection.
        let mut other = connections.vault.read().unwrap();
        other.device_id = Uuid::now_v7();
        let mut body = other.connection(created.id).unwrap().1.clone();
        body.display_name = "Renamed".to_owned();
        other.put(
            created.id,
            RecordScope::Synced,
            KnownBody::Connection(body),
            created.updated_at_ms + 1,
        );

        // The frontend sends the complete form, also with the values that the
        // user did not change.
        let changes = serde_json::from_value(json!({
            "displayName": "Home",
            "server": { "type": "url", "url": "https://one.test" },
            "credential": { "type": "token", "token": "new" },
        }))
        .unwrap();
        std::thread::sleep(std::time::Duration::from_millis(5));
        let updated = connections.update(created.id, changes).unwrap();
        assert_eq!(updated.updated_at_ms, created.updated_at_ms);
        connections
            .vault
            .update(|contents| {
                contents.merge(other.records.into_values());
                Ok::<_, CommandError>(())
            })
            .unwrap();

        assert_eq!(connections.list().unwrap()[0].display_name, "Renamed");
        assert_eq!(stored_token(&connections, created.id), "new");
    }

    #[test]
    fn rename_keeps_the_credential_and_delete_removes_the_connection() {
        let (_directory, connections) = setup();
        let created = connections
            .create(grafana("https://one.test", false))
            .unwrap();
        let rename = ConnectionChanges {
            display_name: Some("Renamed".to_owned()),
            ..Default::default()
        };

        let renamed = connections.update(created.id, rename).unwrap();
        assert_eq!(renamed.display_name, "Renamed");
        assert_eq!(stored_token(&connections, created.id), "secret-token");

        assert_eq!(connections.delete(created.id).unwrap().id, created.id);
        assert!(connections.list().unwrap().is_empty());
        assert_eq!(
            connections.delete(created.id),
            Err(ErrorCode::ConnectionNotFound.into())
        );
    }
}
