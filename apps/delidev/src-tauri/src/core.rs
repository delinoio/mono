// SPDX-License-Identifier: Apache-2.0

//! Connects the vault, the cache and the HTTP client for every command.

use std::{future::Future, sync::Arc, time::Instant};

use reqwest::Method;
use serde::{Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use url::Url;
use uuid::Uuid;

use crate::{
    cache::{Cache, Cached},
    connections::{Connection, ConnectionChanges, Connections, Region, Server},
    error::{CommandError, ErrorCode, Field},
    http::{AnyResponse, Body, Endpoint, HttpClient, Request, Response},
    oauth::{Grant, OAuthConfig, Permissions},
    operation::{Operation, log_result},
    secret::Secret,
    service::ServiceId,
    sign_in::{Purpose, SignIn, SignInInput, SignIns, validate_completed_text},
    vault::{
        now_ms,
        record::{Contents, Credential, Record, RecordScope},
    },
};

/// Addresses of the services that a user does not configure.
#[derive(Debug, Clone)]
pub struct Endpoints {
    pub sentry_us: Endpoint,
    pub sentry_eu: Endpoint,
    pub cloudflare: Endpoint,
    pub posthog_us: Endpoint,
    pub posthog_eu: Endpoint,
    pub supabase: Endpoint,
    pub search_console: Endpoint,
    pub firebase: Endpoint,
    /// The relay that Delino hosts.
    pub relay: Endpoint,
    /// Google Drive.
    pub google: Endpoint,
}

impl Default for Endpoints {
    fn default() -> Self {
        Self {
            // `sentry.io` does not return the data of an organization in the
            // EU. <https://docs.sentry.io/organization/data-storage-location/>
            sentry_us: Endpoint::https("https://us.sentry.io/"),
            sentry_eu: Endpoint::https("https://de.sentry.io/"),
            cloudflare: Endpoint::https("https://api.cloudflare.com/client/v4/"),
            posthog_us: Endpoint::https("https://us.posthog.com/"),
            posthog_eu: Endpoint::https("https://eu.posthog.com/"),
            supabase: Endpoint::https("https://api.supabase.com/"),
            search_console: Endpoint::https("https://searchconsole.googleapis.com/"),
            firebase: Endpoint::https("https://firebase.googleapis.com/"),
            relay: Endpoint::https("https://delidev.api.delino.io/"),
            google: Endpoint::https("https://www.googleapis.com/"),
        }
    }
}

/// Result of a command that reads from a service.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ServiceData<T> {
    /// The current data, or the last successful data when `failure` is set.
    pub data: Option<T>,
    pub fetched_at_ms: Option<u64>,
    pub failure: Option<CommandError>,
}

/// What a command needs to know before it calls a service.
#[derive(Debug, Clone, Copy)]
pub struct Target {
    pub operation: Operation,
    pub connection_id: Uuid,
    /// Services that support the command.
    pub services: &'static [ServiceId],
}

/// Access to the service of one connection.
#[derive(Clone)]
pub struct Session {
    pub service_id: ServiceId,
    pub endpoint: Endpoint,
    connection_id: Uuid,
    credential: Secret,
    credential_revision: Option<(Uuid, u64)>,
    http: HttpClient,
}

impl Session {
    fn request(&self, method: Method, url: Url, body: Option<Value>) -> Request<'_> {
        Request {
            method,
            url,
            allow_http: self.endpoint.allow_http,
            credential: Some(&self.credential),
            body: body.map(Body::Json),
        }
    }

    pub async fn send(
        &self,
        method: Method,
        url: Url,
        body: Option<Value>,
    ) -> Result<Response, CommandError> {
        self.http.send(self.request(method, url, body)).await
    }

    /// Returns the response also when the service rejected the request, because
    /// some services explain a rejection in the body.
    pub async fn send_any(
        &self,
        method: Method,
        url: Url,
        body: Option<Value>,
    ) -> Result<AnyResponse, CommandError> {
        self.http.send_any(self.request(method, url, body)).await
    }

    pub async fn get(&self, url: Url) -> Result<Response, CommandError> {
        self.send(Method::GET, url, None).await
    }
}

/// The app state that the commands use.
#[derive(Clone)]
pub struct Core {
    connections: Connections,
    cache: Cache,
    /// Without trusted certificates, only the requests to services fail. The
    /// app still starts and shows the stored data.
    http: Result<HttpClient, CommandError>,
    endpoints: Arc<Endpoints>,
    oauth: Arc<OAuthConfig>,
    sign_ins: Arc<SignIns>,
    /// One refresh at a time. Two refreshes with the same refresh token would
    /// end the sign-in at a service that rotates it. A file lock does the same
    /// for several app processes.
    refresh: Arc<tokio::sync::Mutex<()>>,
}

/// What the vault says about the connection of a command.
struct Resolved {
    service_id: ServiceId,
    endpoint: Endpoint,
    credential: Credential,
    credential_revision: Option<(Uuid, u64)>,
}

impl Core {
    pub fn new(
        connections: Connections,
        cache: Cache,
        http: Result<HttpClient, CommandError>,
        endpoints: Endpoints,
        oauth: OAuthConfig,
    ) -> Self {
        Self {
            connections,
            cache,
            http,
            endpoints: Arc::new(endpoints),
            oauth: Arc::new(oauth),
            sign_ins: Arc::default(),
            refresh: Arc::default(),
        }
    }

    pub fn connections(&self) -> &Connections {
        &self.connections
    }

    pub fn oauth(&self) -> &OAuthConfig {
        &self.oauth
    }

    pub fn http(&self) -> Result<&HttpClient, CommandError> {
        self.http.as_ref().map_err(|error| *error)
    }

    pub fn endpoints(&self) -> &Endpoints {
        &self.endpoints
    }

    pub fn sign_ins(&self) -> &SignIns {
        &self.sign_ins
    }

    pub fn update_connection(
        &self,
        id: Uuid,
        changes: ConnectionChanges,
    ) -> Result<Connection, CommandError> {
        // The new credential can belong to another account.
        let replaces_credential = changes.credential.is_some();
        let updated = self.connections.update(id, changes)?;
        if replaces_credential {
            self.remove_cached(id)?;
        }
        Ok(updated)
    }

    pub fn delete_connection(&self, id: Uuid) -> Result<Connection, CommandError> {
        let deleted = self.connections.delete(id)?;
        self.remove_cached(id)?;
        Ok(deleted)
    }

    pub fn reset_vault(&self) -> Result<(), CommandError> {
        self.connections.vault().reset()?;
        self.cache
            .remove_all()
            .map_err(|_| ErrorCode::StorageFailed.into())
    }

    fn remove_cached(&self, id: Uuid) -> Result<(), CommandError> {
        self.cache
            .remove_connection(id)
            .map_err(|_| ErrorCode::StorageFailed.into())
    }

    /// Runs `work` on a thread that may block.
    pub async fn blocking<T: Send + 'static>(
        &self,
        work: impl FnOnce(&Self) -> Result<T, CommandError> + Send + 'static,
    ) -> Result<T, CommandError> {
        let core = self.clone();
        tauri::async_runtime::spawn_blocking(move || work(&core))
            .await
            .unwrap_or_else(|_| Err(ErrorCode::Internal.into()))
    }

    /// Runs a local operation and logs its result.
    pub async fn local<T: Send + 'static>(
        &self,
        operation: Operation,
        service_id: Option<ServiceId>,
        connection_id: Option<Uuid>,
        work: impl FnOnce(&Self) -> Result<T, CommandError> + Send + 'static,
    ) -> Result<T, CommandError> {
        let started = Instant::now();
        let result = self.blocking(work).await;
        log_result(operation, service_id, connection_id, started, &result);
        result
    }

    fn resolve(&self, target: Target) -> Result<Resolved, CommandError> {
        let id = target.connection_id;
        let contents = self.connections.vault().read()?;
        let (_, body) = contents
            .connection(id)
            .ok_or(ErrorCode::ConnectionNotFound)?;
        if !target.services.contains(&body.service_id) {
            return Err(ErrorCode::WrongService.into());
        }
        let endpoint = match (body.service_id, &body.server) {
            (ServiceId::Sentry, Some(Server::Region { region })) => match region {
                Region::Us => self.endpoints.sentry_us.clone(),
                Region::Eu => self.endpoints.sentry_eu.clone(),
            },
            (ServiceId::Cloudflare, _) => self.endpoints.cloudflare.clone(),
            (ServiceId::Supabase, _) => self.endpoints.supabase.clone(),
            (ServiceId::SearchConsole, _) => self.endpoints.search_console.clone(),
            (ServiceId::Firebase, _) => self.endpoints.firebase.clone(),
            (ServiceId::Posthog, Some(Server::Region { region })) => match region {
                Region::Us => self.endpoints.posthog_us.clone(),
                Region::Eu => self.endpoints.posthog_eu.clone(),
            },
            (
                _,
                Some(Server::Url {
                    url,
                    accept_insecure_http,
                }),
            ) => Endpoint {
                url: url.clone(),
                allow_http: *accept_insecure_http,
            },
            _ => return Err(CommandError::invalid(Field::Server)),
        };
        Ok(Resolved {
            service_id: body.service_id,
            endpoint,
            credential: contents
                .credential(id)
                .cloned()
                .ok_or(ErrorCode::CredentialMissing)?,
            credential_revision: contents.credential_revision(id),
        })
    }

    async fn session(&self, target: Target) -> Result<Session, CommandError> {
        let http = self.http.clone()?;
        let resolved = self.blocking(move |core| core.resolve(target)).await?;
        let (resolved, credential) = match &resolved.credential {
            Credential::Token { token } => {
                let token = token.clone();
                (resolved, token)
            }
            Credential::OAuth(grant) if grant.is_fresh(now_ms()) => {
                let token = grant.access_token.clone();
                (resolved, token)
            }
            Credential::OAuth(_) => self.refreshed(target, &http).await?,
        };

        Ok(Session {
            service_id: resolved.service_id,
            endpoint: resolved.endpoint,
            connection_id: target.connection_id,
            credential,
            credential_revision: resolved.credential_revision,
            http,
        })
    }

    /// Refreshes the access token of a connection and returns the new one.
    async fn refreshed(
        &self,
        target: Target,
        http: &HttpClient,
    ) -> Result<(Resolved, Secret), CommandError> {
        let _one_at_a_time = self.refresh.lock().await;
        let _one_process = self
            .blocking(|core| Ok(core.connections.vault().lock_refresh()?))
            .await?;
        // Another command or app process can have refreshed the token in the
        // meantime.
        let resolved = self.blocking(move |core| core.resolve(target)).await?;
        let old = match &resolved.credential {
            Credential::Token { token } => {
                let token = token.clone();
                return Ok((resolved, token));
            }
            Credential::OAuth(grant) if grant.is_fresh(now_ms()) => {
                let token = grant.access_token.clone();
                return Ok((resolved, token));
            }
            Credential::OAuth(grant) => grant.clone(),
        };

        let provider = self
            .oauth
            .provider(resolved.service_id)
            .ok_or(ErrorCode::CredentialExpired)?;
        let refreshed = provider.refresh(http, &old).await?;
        let stored = self
            .blocking(move |core| core.save_refreshed(target.connection_id, &old, refreshed))
            .await?;
        Ok((resolved, stored.access_token))
    }

    /// Stores refreshed tokens. Another app process can have changed the
    /// credential during the request; its version stays then.
    fn save_refreshed(
        &self,
        connection_id: Uuid,
        old: &Grant,
        refreshed: Option<Grant>,
    ) -> Result<Grant, CommandError> {
        self.connections.vault().update(|contents| {
            match (contents.credential(connection_id), refreshed) {
                (Some(Credential::OAuth(current)), _) if current != old => Ok(current.clone()),
                (Some(Credential::OAuth(_)), Some(grant)) => {
                    contents.set_credential(
                        connection_id,
                        RecordScope::Device,
                        Credential::OAuth(grant.clone()),
                        now_ms(),
                    );
                    Ok(grant)
                }
                _ => Err(ErrorCode::CredentialExpired.into()),
            }
        })
    }

    pub async fn start_sign_in(&self, input: SignInInput) -> Result<SignIn, CommandError> {
        let started = Instant::now();
        let connection = input.connection.clone();
        let service_id = self
            .blocking(move |core| core.connections.sign_in_service(&connection))
            .await;
        let result = match service_id {
            Ok(service_id) => {
                let permissions = input.permissions();
                let purpose = Purpose::Connection {
                    service_id,
                    connection: input.connection,
                };
                self.prepare_sign_in(purpose, permissions).await
            }
            Err(error) => Err(error),
        };
        log_result(
            Operation::SignInStart,
            service_id.ok(),
            None,
            started,
            &result,
        );
        result
    }

    pub async fn prepare_sign_in(
        &self,
        purpose: Purpose,
        permissions: Permissions,
    ) -> Result<SignIn, CommandError> {
        let provider = match purpose.service_id() {
            Some(service_id) => self
                .oauth
                .provider(service_id)
                .filter(|provider| self.oauth.supports(service_id, provider.method())),
            None => self
                .oauth
                .settings_sync()
                .filter(|_| self.oauth.supports_settings_sync()),
        }
        .filter(|provider| provider.has_access(permissions))
        .ok_or(ErrorCode::SignInUnavailable)?;
        // The previous sign-in can hold the loopback port that this one needs.
        self.sign_ins.cancel_current();
        let flow = provider.start(&self.http.clone()?, permissions).await?;
        Ok(self.sign_ins.insert(purpose, provider.method(), flow))
    }

    pub async fn finish_sign_in(
        &self,
        id: Uuid,
        completed_text: String,
    ) -> Result<Connection, CommandError> {
        let started = Instant::now();
        let is_expected = |purpose: &Purpose| matches!(purpose, Purpose::Connection { .. });
        let (purpose, answer) = self
            .wait_for_sign_in(id, &completed_text, is_expected)
            .await?;
        let service_id = purpose.service_id();
        let result = match (answer, purpose) {
            (Ok(credential), Purpose::Connection { connection, .. }) => {
                self.blocking(move |core| {
                    let saved = core.connections.save_sign_in(connection, credential)?;
                    // The new sign-in can belong to another account.
                    core.remove_cached(saved.id)?;
                    Ok(saved)
                })
                .await
            }
            (Ok(_), Purpose::SettingsSync) => Err(ErrorCode::Internal.into()),
            (Err(error), _) => Err(error),
        };
        log_result(
            Operation::SignInWait,
            service_id,
            result.as_ref().ok().map(|connection| connection.id),
            started,
            &result,
        );
        result
    }

    /// Waits for the sign-in of settings sync and returns its tokens.
    pub async fn wait_for_sync_sign_in(
        &self,
        id: Uuid,
        completed_text: &str,
    ) -> Result<Credential, CommandError> {
        let is_expected = |purpose: &Purpose| *purpose == Purpose::SettingsSync;
        self.wait_for_sign_in(id, completed_text, is_expected)
            .await?
            .1
    }

    /// The outer result fails when there is no such sign-in to wait for.
    async fn wait_for_sign_in(
        &self,
        id: Uuid,
        completed_text: &str,
        is_expected: impl FnOnce(&Purpose) -> bool,
    ) -> Result<(Purpose, Result<Credential, CommandError>), CommandError> {
        validate_completed_text(completed_text)?;
        let waiting = self.sign_ins.wait(id, is_expected)?;
        let http = self.http.clone()?;
        let answer = tokio::select! {
            answer = waiting.flow.finish(&http, completed_text) => answer,
            () = waiting.canceled.notified() => Err(ErrorCode::SignInCanceled.into()),
        };
        self.sign_ins.cancel(id);
        Ok((waiting.purpose, answer))
    }

    /// Merges the records of another copy into the vault and returns the
    /// result. Data that belongs to a deleted connection or an old credential
    /// is deleted, as after a change on this device.
    pub fn merge_records(&self, records: Vec<Record>) -> Result<Contents, CommandError> {
        let vault = self.connections.vault();
        let current = vault.read()?;
        let mut merged = current.clone();
        merged.merge(records.iter().cloned());
        // Without a difference, no write to the file and to secure storage is
        // necessary.
        if merged.records == current.records {
            return Ok(current);
        }
        let (before, after) = vault.update(|contents| {
            let before = contents.clone();
            contents.merge(records);
            Ok::<_, CommandError>((before, contents.clone()))
        })?;
        for (record, _) in before.connections() {
            let id = record.id;
            if after.connection(id).is_none()
                || after.credential_revision(id) != before.credential_revision(id)
            {
                self.remove_cached(id)?;
            }
        }
        Ok(after)
    }

    /// The key of cached data. It names the credential, so that requests with
    /// different credentials never replace the data of each other.
    fn cache_key(revision: Option<(Uuid, u64)>, key: &Value) -> Value {
        json!([revision, key])
    }

    /// Stores data unless the credential changed during the request. The second
    /// check runs after the write, so either this call or the change deletes
    /// data that does not belong to the connection any more.
    fn store<T: Serialize>(&self, session: &Session, key: &Value, data: &T, fetched_at_ms: u64) {
        let id = session.connection_id;
        let is_current = || {
            self.connections.vault().read().is_ok_and(|contents| {
                contents.credential_revision(id) == session.credential_revision
            })
        };
        // A write can delete the oldest data, which belongs to the current
        // credential.
        if !is_current() {
            return;
        }
        let key = Self::cache_key(session.credential_revision, key);
        // Without cached data the command still has its result, so a full disk
        // is not a failure here.
        let _ = self.cache.store(id, &key, data, fetched_at_ms);
        if !is_current() {
            self.cache.remove(id, &key);
        }
    }

    /// Loads the last data of the current credential.
    fn load<T: DeserializeOwned>(
        &self,
        id: Uuid,
        key: &Value,
    ) -> Result<Option<Cached<T>>, CommandError> {
        let revision = self.connections.vault().read()?.credential_revision(id);
        Ok(self.cache.load(id, &Self::cache_key(revision, key)))
    }

    /// Reads from a service and keeps the data for a later failure. `arguments`
    /// identify the data together with the operation.
    ///
    /// A failed connection is part of a successful result, so that the frontend
    /// can show the last data with it. The call fails only when the vault, the
    /// connection or an argument is not usable.
    pub async fn read<T, F>(
        &self,
        target: Target,
        arguments: Value,
        fetch: impl FnOnce(Session) -> F,
    ) -> Result<ServiceData<T>, CommandError>
    where
        T: Clone + Serialize + DeserializeOwned + Send + 'static,
        F: Future<Output = Result<T, CommandError>>,
    {
        let started = Instant::now();
        let id = target.connection_id;
        let key = json!([format!("{:?}", target.operation), arguments]);
        let session = self.session(target).await;
        let service_id = session.as_ref().ok().map(|session| session.service_id);

        let result = match session {
            Ok(session) => match fetch(session.clone()).await {
                Ok(data) => {
                    let fetched_at_ms = now_ms();
                    let (key, copy) = (key.clone(), data.clone());
                    self.blocking(move |core| {
                        core.store(&session, &key, &copy, fetched_at_ms);
                        Ok(())
                    })
                    .await
                    .map(|()| (data, fetched_at_ms))
                }
                Err(error) => Err(error),
            },
            Err(error) => Err(error),
        };
        log_result(target.operation, service_id, Some(id), started, &result);

        match result {
            Ok((data, fetched_at_ms)) => Ok(ServiceData {
                data: Some(data),
                fetched_at_ms: Some(fetched_at_ms),
                failure: None,
            }),
            Err(failure) if failure.code.is_connection_failure() => {
                let cached = self.blocking(move |core| core.load::<T>(id, &key)).await?;
                Ok(ServiceData {
                    fetched_at_ms: cached.as_ref().map(|cached| cached.fetched_at_ms),
                    data: cached.map(|cached| cached.data),
                    failure: Some(failure),
                })
            }
            Err(error) => Err(error),
        }
    }

    /// Changes data at a service. Every failure is an error of the command.
    pub async fn change<T, F>(
        &self,
        target: Target,
        work: impl FnOnce(Session) -> F,
    ) -> Result<T, CommandError>
    where
        F: Future<Output = Result<T, CommandError>>,
    {
        let started = Instant::now();
        let session = self.session(target).await;
        let service_id = session.as_ref().ok().map(|session| session.service_id);
        let result = match session {
            Ok(session) => work(session).await,
            Err(error) => Err(error),
        };
        log_result(
            target.operation,
            service_id,
            Some(target.connection_id),
            started,
            &result,
        );
        result
    }
}

#[cfg(test)]
pub mod testing {
    use std::time::Duration;

    use super::*;
    use crate::{
        http::{Limits, testing::Fixture},
        vault::{Vault, key_store::testing::MemoryKeyStore, testing::TestDirectory},
    };

    /// Runs one service function against a fixture.
    pub fn run<T, F: Future<Output = Result<T, CommandError>>>(
        service_id: ServiceId,
        fixture: &Fixture,
        work: impl FnOnce(Session) -> F,
    ) -> Result<T, CommandError> {
        let test = TestCore::new(service_id, &fixture.url);
        let target = Target {
            operation: Operation::ConnectionList,
            connection_id: test.connection_id,
            services: &ServiceId::ALL,
        };
        tauri::async_runtime::block_on(test.core.change(target, work))
    }

    /// A core with one connection whose service is a fixture.
    pub struct TestCore {
        pub core: Core,
        pub connection_id: Uuid,
        pub directory: TestDirectory,
    }

    impl TestCore {
        /// Uses `url` for services with a fixed address and for `server`.
        pub fn new(service_id: ServiceId, url: &Url) -> Self {
            Self::with_relay(service_id, url, url)
        }

        pub fn with_relay(service_id: ServiceId, url: &Url, relay: &Url) -> Self {
            let directory = TestDirectory::new();
            let vault = Vault::new(directory.0.clone(), Arc::new(MemoryKeyStore::default()));
            let connections = Connections::new(Arc::new(vault));
            let endpoint = Endpoint {
                url: url.clone(),
                allow_http: true,
            };
            let limits = Limits {
                connect_timeout: Duration::from_secs(5),
                total_timeout: Duration::from_secs(5),
                ..Limits::default()
            };
            let core = Core::new(
                connections,
                Cache::new(directory.0.join("cache")),
                HttpClient::new(limits),
                Endpoints {
                    sentry_us: endpoint.clone(),
                    sentry_eu: endpoint.clone(),
                    cloudflare: endpoint.clone(),
                    posthog_us: endpoint.clone(),
                    posthog_eu: endpoint.clone(),
                    supabase: endpoint.clone(),
                    search_console: endpoint.clone(),
                    firebase: endpoint.clone(),
                    relay: Endpoint {
                        url: relay.clone(),
                        ..endpoint.clone()
                    },
                    google: endpoint,
                },
                OAuthConfig::fixture(url),
            );
            let server = match service_id.server_requirement() {
                crate::service::ServerRequirement::None => Value::Null,
                crate::service::ServerRequirement::Region => {
                    json!({ "type": "region", "region": "us" })
                }
                _ => json!({ "type": "url", "url": url, "acceptInsecureHttp": true }),
            };
            let connection = if service_id.accepts_token() {
                let input = serde_json::from_value(json!({
                    "serviceId": service_id,
                    "displayName": "Fixture",
                    "server": server,
                    "credential": { "type": "token", "token": "secret-token" },
                }));
                core.connections.create(input.unwrap())
            } else {
                let target = json!({ "serviceId": service_id, "displayName": "Fixture" });
                let grant = json!({
                    "type": "oauth",
                    "id": Uuid::now_v7(),
                    "access": "read",
                    "accessToken": "secret-token",
                });
                core.connections.save_sign_in(
                    serde_json::from_value(target).unwrap(),
                    serde_json::from_value(grant).unwrap(),
                )
            };
            let connection_id = connection.unwrap().id;
            Self {
                core,
                connection_id,
                directory,
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::{testing::TestCore, *};
    use crate::http::testing::{Fixture, ok, respond};

    const SERVICES: &[ServiceId] = &[ServiceId::Sentry];

    fn target(test: &TestCore) -> Target {
        Target {
            operation: Operation::IssuesList,
            connection_id: test.connection_id,
            services: SERVICES,
        }
    }

    fn read(test: &TestCore) -> Result<ServiceData<u32>, CommandError> {
        tauri::async_runtime::block_on(test.core.read(
            target(test),
            json!(["same"]),
            |session| async move {
                let url = session.endpoint.path(&["number"])?;
                session.get(url).await?.json()
            },
        ))
    }

    fn cached_files(test: &TestCore) -> usize {
        fs::read_dir(
            test.directory
                .0
                .join("cache")
                .join(test.connection_id.to_string()),
        )
        .map_or(0, |entries| entries.count())
    }

    #[test]
    fn a_failure_returns_the_last_successful_data() {
        let fixture = Fixture::new(vec![
            respond(401, &[], ""),
            ok(json!(7)),
            respond(429, &["Retry-After: 2"], ""),
            respond(200, &[], "not JSON"),
        ]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);

        let first = read(&test).unwrap();
        assert_eq!((first.data, first.fetched_at_ms), (None, None));
        assert_eq!(first.failure.unwrap().code, ErrorCode::CredentialExpired);

        let success = read(&test).unwrap();
        assert_eq!((success.data, success.failure), (Some(7), None));

        let limited = read(&test).unwrap();
        assert_eq!(limited.data, Some(7));
        assert_eq!(limited.fetched_at_ms, success.fetched_at_ms);
        assert_eq!(limited.failure.unwrap().retry_after_ms, Some(2000));

        let unreadable = read(&test).unwrap();
        assert_eq!(unreadable.data, Some(7));
        assert_eq!(
            unreadable.failure.unwrap().code,
            ErrorCode::UnreadableResponse
        );
    }

    #[test]
    fn a_sentry_connection_uses_the_address_of_its_region() {
        let mut test = TestCore::new(ServiceId::Sentry, &Url::parse("http://127.0.0.1/").unwrap());
        test.core.endpoints = Arc::new(Endpoints::default());

        for (region, expected) in [
            ("eu", "https://de.sentry.io/"),
            ("us", "https://us.sentry.io/"),
        ] {
            let changes = serde_json::from_value(json!({
                "server": { "type": "region", "region": region },
                "credential": { "type": "token", "token": "t" },
            }))
            .unwrap();
            test.core
                .update_connection(test.connection_id, changes)
                .unwrap();

            let resolved = test.core.resolve(target(&test)).unwrap();
            assert_eq!(resolved.endpoint.url.as_str(), expected);
        }
    }

    #[test]
    fn deleting_a_connection_deletes_its_data() {
        let fixture = Fixture::new(vec![ok(json!(7))]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        read(&test).unwrap();
        assert_eq!(cached_files(&test), 1);

        test.core.delete_connection(test.connection_id).unwrap();

        assert_eq!(cached_files(&test), 0);
        assert_eq!(
            read(&test),
            Err(CommandError::from(ErrorCode::ConnectionNotFound))
        );
    }

    #[test]
    fn a_new_credential_deletes_the_data_of_the_old_one() {
        let fixture = Fixture::new(vec![ok(json!(7))]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        read(&test).unwrap();
        let revision = || {
            test.core.connections().list().unwrap()[0]
                .credential_revision
                .clone()
        };
        let first = revision();
        assert!(first.is_some());

        let rename = serde_json::from_value(json!({ "displayName": "New" })).unwrap();
        test.core
            .update_connection(test.connection_id, rename)
            .unwrap();
        assert_eq!(cached_files(&test), 1);
        assert_eq!(revision(), first);
        let credential =
            serde_json::from_value(json!({ "credential": { "type": "token", "token": "b" } }))
                .unwrap();
        test.core
            .update_connection(test.connection_id, credential)
            .unwrap();
        assert_eq!(cached_files(&test), 0);
        assert_ne!(revision(), first);
    }

    #[test]
    fn a_response_after_the_deletion_leaves_no_data() {
        let fixture = Fixture::new(vec![ok(json!(7))]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        let core = test.core.clone();
        let id = test.connection_id;

        let result = tauri::async_runtime::block_on(test.core.read(
            target(&test),
            json!([]),
            |session| async move {
                let url = session.endpoint.path(&["number"])?;
                let number: u32 = session.get(url).await?.json()?;
                core.blocking(move |core| core.delete_connection(id))
                    .await?;
                Ok(number)
            },
        ));

        assert_eq!(result.unwrap().data, Some(7));
        assert_eq!(cached_files(&test), 0);
    }

    fn sign_in(test: &TestCore, input: Value) -> Result<SignIn, CommandError> {
        let input = serde_json::from_value(input).unwrap();
        tauri::async_runtime::block_on(test.core.start_sign_in(input))
    }

    fn device_response(url: &Url) -> String {
        ok(json!({
            "device_code": "device",
            "user_code": "ABCD-EFGH",
            "verification_uri": url,
            "expires_in": 600,
            "interval": 1,
        }))
    }

    /// A Cloudflare connection whose access token is already expired.
    fn signed_in(responses: Vec<String>) -> (Fixture, TestCore) {
        let fixture = Fixture::new(responses);
        let test = TestCore::new(ServiceId::Cloudflare, &fixture.url);
        let grant = serde_json::from_value(json!({
            "type": "oauth",
            "id": Uuid::now_v7(),
            "access": "read",
            "accessToken": "old",
            "refreshToken": "r1",
            "expiresAtMs": 1,
        }))
        .unwrap();
        let target = serde_json::from_value(json!({ "connectionId": test.connection_id })).unwrap();
        test.core.connections.save_sign_in(target, grant).unwrap();
        (fixture, test)
    }

    fn cloudflare_target(test: &TestCore) -> Target {
        Target {
            services: &[ServiceId::Cloudflare],
            ..target(test)
        }
    }

    #[test]
    fn a_browser_sign_in_creates_a_connection_on_this_device() {
        let fixture = Fixture::new(vec![ok(json!({ "access_token": "access" }))]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        let started = sign_in(
            &test,
            json!({ "serviceId": "firebase", "displayName": " Apps ", "access": "read" }),
        )
        .unwrap();
        let page = test.core.sign_ins.page(started.id).unwrap();
        let user = std::thread::spawn(move || {
            crate::oauth::testing::visit_redirect(&page, "code=good&state=STATE")
        });

        let connection =
            tauri::async_runtime::block_on(test.core.finish_sign_in(started.id, "Done".into()))
                .unwrap();

        assert!(user.join().unwrap().ends_with("Done"));
        assert_eq!(started.user_code, None);
        let json = serde_json::to_value(&connection).unwrap();
        assert_eq!(json["displayName"], "Apps");
        assert_eq!(json["signInMethod"], "browser");
        assert_eq!(json["access"], "read");
        assert_eq!(json["credentialState"], "stored");
        assert!(!json.to_string().contains("good"));
        let contents = test.core.connections.vault().read().unwrap();
        let synced = contents
            .records
            .values()
            .filter(|record| record.scope == RecordScope::Synced);
        assert!(
            !serde_json::to_string(&synced.collect::<Vec<_>>())
                .unwrap()
                .contains("accessToken")
        );
        // The sign-in is over.
        assert_eq!(
            test.core.sign_ins.page(started.id),
            Err(ErrorCode::SignInNotFound.into())
        );
    }

    #[test]
    fn a_device_sign_in_stores_the_region_of_the_connection() {
        let fixture = Fixture::with_url(|url| {
            vec![
                device_response(url),
                ok(json!({ "access_token": "access" })),
            ]
        });
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        let region = json!({ "type": "region", "region": "eu" });
        let started = sign_in(
            &test,
            json!({
                "serviceId": "sentry",
                "displayName": "Acme",
                "server": region,
                "access": "read",
            }),
        )
        .unwrap();

        let connection =
            tauri::async_runtime::block_on(test.core.finish_sign_in(started.id, String::new()))
                .unwrap();

        assert_eq!(serde_json::to_value(connection.server).unwrap(), region);
    }

    #[test]
    fn a_sign_in_can_be_canceled_and_replaced() {
        let fixture = Fixture::with_url(|url| vec![device_response(url), device_response(url)]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);
        let input = json!({ "connectionId": test.connection_id, "access": "read-write" });
        let first = sign_in(&test, input.clone()).unwrap();
        assert_eq!(first.user_code.as_deref(), Some("ABCD-EFGH"));
        let core = test.core.clone();
        let waiting = std::thread::spawn(move || {
            tauri::async_runtime::block_on(core.finish_sign_in(first.id, String::new()))
        });
        while !test.core.sign_ins.is_waiting(first.id) {
            std::thread::yield_now();
        }

        let second = sign_in(&test, input).unwrap();

        assert_eq!(
            waiting.join().unwrap(),
            Err(ErrorCode::SignInCanceled.into())
        );
        test.core.sign_ins.cancel(second.id);
        assert_eq!(
            tauri::async_runtime::block_on(test.core.finish_sign_in(second.id, String::new())),
            Err(ErrorCode::SignInNotFound.into())
        );
    }

    #[test]
    fn a_sign_in_that_the_app_cannot_start_is_an_error() {
        let fixture = Fixture::new(vec![]);
        let test = TestCore::new(ServiceId::Sentry, &fixture.url);

        for (input, expected) in [
            (
                json!({ "serviceId": "supabase", "displayName": "x", "access": "read" }),
                ErrorCode::SignInUnavailable.into(),
            ),
            (
                json!({ "serviceId": "firebase", "displayName": "x", "access": "read-write" }),
                ErrorCode::SignInUnavailable.into(),
            ),
            (
                json!({ "serviceId": "firebase", "displayName": "", "access": "read" }),
                CommandError::invalid(Field::DisplayName),
            ),
            (
                json!({ "serviceId": "sentry", "displayName": "x", "access": "read" }),
                CommandError::invalid(Field::Server),
            ),
            (
                json!({ "connectionId": Uuid::now_v7(), "access": "read" }),
                ErrorCode::ConnectionNotFound.into(),
            ),
        ] {
            assert_eq!(sign_in(&test, input), Err(expected));
        }
    }

    #[test]
    fn concurrent_requests_refresh_an_expired_token_once() {
        let (fixture, test) = signed_in(vec![
            ok(json!({ "access_token": "new", "refresh_token": "r2", "expires_in": 3600 })),
            ok(json!(1)),
            ok(json!(1)),
            ok(json!(1)),
        ]);
        let fetch = |session: Session| async move {
            let url = session.endpoint.path(&["number"])?;
            session.get(url).await?.json::<u32>()
        };
        // Another app process shares only the files.
        let other = Core {
            refresh: Arc::default(),
            ..test.core.clone()
        };

        let (first, second, third) = tauri::async_runtime::block_on(async {
            tokio::join!(
                test.core.read(cloudflare_target(&test), json!([1]), fetch),
                test.core.read(cloudflare_target(&test), json!([2]), fetch),
                other.read(cloudflare_target(&test), json!([3]), fetch),
            )
        });

        for result in [first, second, third] {
            assert_eq!(result.unwrap().data, Some(1));
        }
        let received = fixture.received();
        assert_eq!(received[0].line, "POST /token");
        assert_eq!(received.len(), 4);
        for request in &received[1..] {
            assert_eq!(request.authorization.as_deref(), Some("Bearer new"));
        }
        // The refresh kept the sign-in, so all results stay in the cache.
        assert_eq!(cached_files(&test), 3);
    }

    #[test]
    fn a_rejected_refresh_needs_a_new_sign_in() {
        let (fixture, test) = signed_in(vec![respond(400, &[], r#"{"error":"invalid_grant"}"#)]);

        let result = tauri::async_runtime::block_on(test.core.read(
            cloudflare_target(&test),
            json!([]),
            |_| async { Ok(1_u32) },
        ));

        assert_eq!(
            result.unwrap().failure.unwrap().code,
            ErrorCode::CredentialExpired
        );
        assert_eq!(fixture.lines(), ["POST /token"]);
    }

    #[test]
    fn a_late_response_keeps_the_data_of_the_new_credential() {
        // The old request succeeds in one round and fails in the other one.
        for (late, expected) in [(ok(json!(1)), Some(1)), (respond(500, &[], ""), Some(7))] {
            let fixture = Fixture::new(vec![ok(json!(7)), late, respond(500, &[], "")]);
            let test = TestCore::new(ServiceId::Sentry, &fixture.url);
            let core = test.core.clone();
            let target = target(&test);
            let credential =
                serde_json::from_value(json!({ "credential": { "type": "token", "token": "b" } }))
                    .unwrap();
            let fetch = |session: Session| async move {
                let url = session.endpoint.path(&["number"])?;
                session.get(url).await?.json::<u32>()
            };

            let old = tauri::async_runtime::block_on(test.core.read(
                target,
                json!(["same"]),
                |session| async move {
                    core.update_connection(target.connection_id, credential)?;
                    core.read(target, json!(["same"]), fetch).await?;
                    fetch(session).await
                },
            ));

            assert_eq!(old.unwrap().data, expected);
            assert_eq!(cached_files(&test), 1);
            let failed = read(&test).unwrap();
            assert_eq!(failed.data, Some(7));
            assert_eq!(failed.failure.unwrap().code, ErrorCode::ServiceFailed);
            assert_eq!(
                fixture.received()[1].authorization.as_deref(),
                Some("Bearer secret-token")
            );
        }
    }

    #[test]
    fn rejects_a_connection_of_another_service() {
        let fixture = Fixture::new(vec![]);
        let test = TestCore::new(ServiceId::Supabase, &fixture.url);

        assert_eq!(read(&test), Err(ErrorCode::WrongService.into()));
    }
}
