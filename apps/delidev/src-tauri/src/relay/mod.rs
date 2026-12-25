// SPDX-License-Identifier: Apache-2.0

//! Notifications through the relay.
//!
//! The relay contract defines the RPCs and the messages. The app keeps the
//! endpoints in the vault as synced records, and its own device credential as a
//! record that never leaves this device.

mod check;
mod client;
mod message;
mod registrations;
mod state;
#[cfg(test)]
pub mod testing;
mod watch;

#[cfg(test)]
mod tests;

use std::{
    collections::{BTreeMap, BTreeSet},
    fs::File,
    path::PathBuf,
    sync::{Arc, Mutex, PoisonError},
    time::{Duration, Instant},
};

use serde::{Deserialize, Serialize};
use serde_json::Map;
use tokio::sync::Notify;
use uuid::Uuid;

pub use self::{
    client::RelayAddress,
    registrations::{DeletedNotifications, Registration, RegistrationRecord, WebhookUrl},
    state::NotificationTexts,
};
use self::{
    client::{CreatedEndpoint, RelayClient, RelayError},
    message::{CheckRequest, Event, Message},
    state::StateStore,
};
use crate::{
    connections::{Server, ServerInput},
    core::Core,
    error::{CommandError, ErrorCode, Field},
    notifier::{LocalNotification, Notifier},
    operation::{Operation, log_result},
    secret::Secret,
    service::ServiceId,
    vault::{
        now_ms,
        record::{
            ConnectionBody, Contents, KnownBody, NotificationEndpointBody, RecordScope,
            RelayDeviceBody, RelaySettingsBody,
        },
    },
};

/// The app must contact the relay at least once in 30 days while it runs. The
/// shorter time leaves room for days on which the relay is not reachable.
const CONTACT_INTERVAL_MS: u64 = 7 * 24 * 60 * 60 * 1000;
/// Notifications that one check of a connection shows.
const MAX_PROBLEMS: usize = 10;

/// How the notifications of a connection start.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum EventSource {
    /// The service sends webhooks to the relay.
    Webhook,
    /// The relay asks the app to read the service.
    CheckRequest,
}

impl EventSource {
    /// The same rule as in the relay.
    const fn supports(self, service_id: ServiceId) -> bool {
        match self {
            Self::Webhook => !matches!(service_id, ServiceId::SearchConsole),
            Self::CheckRequest => {
                matches!(service_id, ServiceId::SearchConsole | ServiceId::Supabase)
            }
        }
    }
}

/// The operating system of this device, as the relay names it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Platform {
    Ios,
    Android,
    Macos,
    Windows,
    Linux,
}

impl Platform {
    pub const fn current() -> Self {
        if cfg!(target_os = "ios") {
            Self::Ios
        } else if cfg!(target_os = "android") {
            Self::Android
        } else if cfg!(target_os = "macos") {
            Self::Macos
        } else if cfg!(windows) {
            Self::Windows
        } else {
            Self::Linux
        }
    }

    /// Mobile devices receive pushes and have no stream.
    const fn has_stream(self) -> bool {
        !matches!(self, Self::Ios | Self::Android)
    }

    /// iOS shows the push of an event itself.
    const fn shows_events(self) -> bool {
        matches!(self, Self::Ios)
    }
}

/// The native side of push notifications on iOS and Android.
///
/// The host project calls [`Relay::wake`] after the platform changed the token
/// and [`Relay::receive_push`] for each message.
pub trait PushTokens: Send + Sync {
    /// The APNs device token in hexadecimal or the FCM registration token.
    /// `None` until the platform gives one.
    fn current(&self) -> Option<Secret>;
}

/// A device without push notifications. The desktop platforms have none. The
/// native host projects of iOS and Android do not ask for a token yet; replace
/// this value there when they do.
pub struct NoPushTokens;

impl PushTokens for NoPushTokens {
    fn current(&self) -> Option<Secret> {
        None
    }
}

/// Times of the connection to the relay.
#[derive(Debug, Clone, Copy)]
pub struct Timing {
    /// The first delay before the app connects again.
    pub min_delay: Duration,
    pub max_delay: Duration,
    /// A stream with this duration sets the delay back to `min_delay`.
    pub stable: Duration,
    /// The longest time without a message. The relay sends a keepalive at least
    /// every 30 seconds.
    pub idle: Duration,
}

impl Default for Timing {
    fn default() -> Self {
        Self {
            min_delay: Duration::from_secs(1),
            max_delay: Duration::from_secs(5 * 60),
            stable: Duration::from_secs(60),
            idle: Duration::from_secs(75),
        }
    }
}

/// Whether this device receives events now.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum RelayConnection {
    /// The device has no notifications, or it receives pushes and needs no
    /// connection.
    Idle,
    Connecting,
    Connected,
    /// The last attempt failed. The app tries again by itself.
    Failed,
}

/// Result of `relay_read` and `relay_update`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RelayInfo {
    #[serde(flatten)]
    pub address: RelayAddress,
    pub is_default: bool,
    pub connection: RelayConnection,
    /// Why the connection is `failed`.
    pub failure: Option<CommandError>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum NotificationState {
    /// The relay sends the events to this device.
    Active,
    /// The app did not reach the relay yet. It tries again by itself.
    Pending,
    /// The user turned the notifications off on this device.
    Off,
    /// The relay does not have the endpoint any more. The user must delete the
    /// notifications and set them up again.
    Missing,
    /// The endpoint belongs to a relay that the app does not use any more. The
    /// user must delete the notifications and set them up again.
    OtherRelay,
}

/// The notifications of one connection.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ConnectionNotifications {
    pub connection_id: Uuid,
    pub service_id: ServiceId,
    pub event_source: EventSource,
    pub state: NotificationState,
    /// What the app registered with the service. Empty when the user added the
    /// endpoint URL without the app.
    pub registrations: Vec<Registration>,
    pub created_at_ms: u64,
}

/// What the vault says about the relay.
struct Snapshot {
    relay: RelayAddress,
    is_default: bool,
    device: Option<RelayDeviceBody>,
    endpoints: Vec<NotificationEndpointBody>,
    muted: BTreeSet<Uuid>,
}

impl Snapshot {
    fn new(contents: &Contents, default: &RelayAddress) -> Self {
        let settings = contents.relay_settings();
        let relay = settings.map_or(default, |settings| &settings.relay).clone();
        let mut endpoints: Vec<_> = contents
            .endpoints()
            .into_iter()
            .map(|(_, endpoint)| endpoint.clone())
            .collect();
        // The first endpoint of a connection defines what the user sees.
        endpoints.sort_by_key(|endpoint| endpoint.relay != relay);
        Self {
            is_default: settings.is_none(),
            device: contents
                .relay_device()
                .filter(|device| device.relay == relay)
                .cloned(),
            endpoints,
            muted: contents.muted(),
            relay,
        }
    }

    fn of_connection(
        &self,
        connection_id: Uuid,
    ) -> impl Iterator<Item = &NotificationEndpointBody> {
        self.endpoints
            .iter()
            .filter(move |endpoint| endpoint.connection_id == connection_id)
    }

    fn state(&self, endpoint: &NotificationEndpointBody) -> NotificationState {
        let id = endpoint.endpoint_id;
        let device = self.device.as_ref();
        if endpoint.relay != self.relay {
            NotificationState::OtherRelay
        } else if self.muted.contains(&id) {
            NotificationState::Off
        } else if device.is_some_and(|device| device.missing.contains(&id)) {
            NotificationState::Missing
        } else if device.is_some_and(|device| device.subscriptions.contains(&id)) {
            NotificationState::Active
        } else {
            NotificationState::Pending
        }
    }

    /// Whether this device wants the events of the endpoint.
    fn is_wanted(&self, endpoint: &NotificationEndpointBody) -> bool {
        matches!(
            self.state(endpoint),
            NotificationState::Active | NotificationState::Pending
        )
    }

    /// Whether the relay should have a subscription of this device.
    ///
    /// The relay deletes an endpoint without a subscription, and then the user
    /// must set up the service again. A device that turned the notifications
    /// off therefore keeps its subscription and ignores the events. That is not
    /// possible on iOS, because the system shows the events itself.
    fn needs_subscription(&self, endpoint: &NotificationEndpointBody, platform: Platform) -> bool {
        match self.state(endpoint) {
            NotificationState::Active | NotificationState::Pending => true,
            NotificationState::Off => {
                !platform.shows_events()
                    && self
                        .device
                        .as_ref()
                        .is_some_and(|device| device.subscriptions.contains(&endpoint.endpoint_id))
            }
            NotificationState::Missing | NotificationState::OtherRelay => false,
        }
    }
}

fn views(contents: &Contents, default: &RelayAddress) -> Vec<ConnectionNotifications> {
    let snapshot = Snapshot::new(contents, default);
    let mut views = BTreeMap::new();
    for endpoint in &snapshot.endpoints {
        let Some((_, connection)) = contents.connection(endpoint.connection_id) else {
            continue;
        };
        views
            .entry(endpoint.connection_id)
            .or_insert_with(|| ConnectionNotifications {
                connection_id: endpoint.connection_id,
                service_id: connection.service_id,
                event_source: endpoint.event_source,
                state: snapshot.state(endpoint),
                registrations: snapshot
                    .of_connection(endpoint.connection_id)
                    .flat_map(|endpoint| &endpoint.registrations)
                    .map(Registration::from)
                    .collect(),
                created_at_ms: endpoint.created_at_ms,
            });
    }
    views.into_values().collect()
}

fn view_of(
    contents: &Contents,
    default: &RelayAddress,
    connection_id: Uuid,
) -> Result<ConnectionNotifications, CommandError> {
    views(contents, default)
        .into_iter()
        .find(|view| view.connection_id == connection_id)
        .ok_or_else(|| ErrorCode::NotificationsNotFound.into())
}

fn find_connection(contents: &Contents, id: Uuid) -> Result<&ConnectionBody, CommandError> {
    contents
        .connection(id)
        .map(|(_, body)| body)
        .ok_or_else(|| ErrorCode::ConnectionNotFound.into())
}

/// A device that the relay knows, with the client for its calls.
#[derive(Clone)]
struct Session {
    client: RelayClient,
    device: RelayDeviceBody,
    /// Why some endpoints do not agree with the vault yet. The other ones work.
    failure: Option<CommandError>,
}

struct Inner {
    core: Core,
    platform: Platform,
    tokens: Arc<dyn PushTokens>,
    notifier: Arc<dyn Notifier>,
    state: StateStore,
    timing: Timing,
    /// Only the process with this lock opens a stream, because a new stream of
    /// a device ends the older one.
    lock_file: PathBuf,
    /// One change of the device or its subscriptions at a time.
    gate: tokio::sync::Mutex<()>,
    /// One check at a time.
    checks: tokio::sync::Mutex<()>,
    /// One change of the registrations at a time.
    registrations: tokio::sync::Mutex<()>,
    changed: Notify,
    connection: Mutex<(RelayConnection, Option<CommandError>)>,
}

/// The app state of the notifications.
#[derive(Clone)]
pub struct Relay(Arc<Inner>);

impl Relay {
    /// `directory` is the private data directory of the app.
    pub fn new(
        core: Core,
        directory: PathBuf,
        platform: Platform,
        tokens: Arc<dyn PushTokens>,
        notifier: Arc<dyn Notifier>,
        timing: Timing,
    ) -> Self {
        Self(Arc::new(Inner {
            core,
            platform,
            tokens,
            notifier,
            state: StateStore::new(directory.join("notifications")),
            timing,
            lock_file: directory.join("relay.lock"),
            gate: tokio::sync::Mutex::default(),
            checks: tokio::sync::Mutex::default(),
            registrations: tokio::sync::Mutex::default(),
            changed: Notify::new(),
            connection: Mutex::new((RelayConnection::Idle, None)),
        }))
    }

    /// Makes the running app compare the vault with the relay soon. Call this
    /// after a change of the connections, of the vault or of the push token.
    pub fn wake(&self) {
        self.0.changed.notify_one();
    }

    fn default_address(&self) -> RelayAddress {
        RelayAddress::from(&self.0.core.endpoints().relay)
    }

    fn set_connection(&self, connection: RelayConnection, failure: Option<CommandError>) {
        *self
            .0
            .connection
            .lock()
            .unwrap_or_else(PoisonError::into_inner) = (connection, failure);
    }

    fn client(&self, relay: &RelayAddress) -> Result<RelayClient, CommandError> {
        Ok(RelayClient::new(self.0.core.http()?.clone(), relay.into()))
    }

    /// Reads the vault.
    async fn read<T: Send + 'static>(
        &self,
        select: impl FnOnce(&Contents, &RelayAddress) -> Result<T, CommandError> + Send + 'static,
    ) -> Result<T, CommandError> {
        let default = self.default_address();
        self.0
            .core
            .blocking(move |core| select(&core.connections().vault().read()?, &default))
            .await
    }

    async fn update<T: Send + 'static>(
        &self,
        change: impl FnOnce(&mut Contents, &RelayAddress) -> Result<T, CommandError> + Send + 'static,
    ) -> Result<T, CommandError> {
        let default = self.default_address();
        self.0
            .core
            .blocking(move |core| {
                core.connections()
                    .vault()
                    .update(|contents| change(contents, &default))
            })
            .await
    }

    async fn snapshot(&self) -> Result<Snapshot, CommandError> {
        self.read(|contents, default| Ok(Snapshot::new(contents, default)))
            .await
    }

    async fn save_device(&self, device: &RelayDeviceBody) -> Result<(), CommandError> {
        let device = device.clone();
        self.update(move |contents, _| {
            contents.set_relay_device(Some(device), now_ms());
            Ok(())
        })
        .await
    }

    /// Forgets a device that the relay does not know any more.
    async fn forget_device(&self, device_id: Uuid) -> Result<(), CommandError> {
        self.update(move |contents, _| {
            if contents
                .relay_device()
                .is_some_and(|device| device.device_id == device_id)
            {
                contents.set_relay_device(None, now_ms());
            }
            Ok(())
        })
        .await
    }

    /// Forgets the device of another relay. That relay deletes it, or it
    /// expires there.
    async fn leave_other_relay(&self) -> Result<(), CommandError> {
        let is_other = |contents: &Contents, default: &RelayAddress| {
            let relay = contents
                .relay_settings()
                .map_or(default, |settings| &settings.relay);
            contents
                .relay_device()
                .filter(|device| device.relay != *relay)
                .cloned()
        };
        // Reading first avoids a write when there is nothing to change.
        if self
            .read(move |contents, default| Ok(is_other(contents, default)))
            .await?
            .is_none()
        {
            return Ok(());
        }
        let old = self
            .update(move |contents, default| {
                let old = is_other(contents, default);
                if old.is_some() {
                    contents.set_relay_device(None, now_ms());
                }
                Ok(old)
            })
            .await?;
        if let Some(old) = old
            && let Ok(client) = self.client(&old.relay)
        {
            tauri::async_runtime::spawn(async move {
                let _ = client.delete_device(&old.credential).await;
            });
        }
        Ok(())
    }

    /// Returns the device of the current relay and registers it when it has
    /// none.
    async fn ensure_device(&self, snapshot: &Snapshot) -> Result<Session, CommandError> {
        let client = self.client(&snapshot.relay)?;
        if let Some(device) = &snapshot.device {
            return Ok(Session {
                client,
                device: device.clone(),
                failure: None,
            });
        }
        let push_token = self.0.tokens.current();
        let registered = client
            .register_device(self.0.platform, push_token.as_ref())
            .await?;
        let device = RelayDeviceBody {
            relay: snapshot.relay.clone(),
            device_id: registered.device_id,
            credential: registered.device_credential,
            contacted_at_ms: now_ms(),
            push_token,
            subscriptions: BTreeSet::new(),
            missing: BTreeSet::new(),
        };
        self.save_device(&device).await?;
        Ok(Session {
            client,
            device,
            failure: None,
        })
    }

    /// Runs `work` with the device. When the relay does not know the device any
    /// more, this registers a new one and runs `work` one more time.
    async fn with_device<T, F>(&self, work: impl Fn(Session) -> F) -> Result<T, CommandError>
    where
        F: Future<Output = Result<T, RelayError>>,
    {
        let mut is_retry = false;
        loop {
            let session = self.ensure_device(&self.snapshot().await?).await?;
            let device_id = session.device.device_id;
            match work(session).await {
                Err(RelayError::Unauthenticated) => {
                    self.forget_device(device_id).await?;
                    if is_retry {
                        return Err(RelayError::Unauthenticated.into());
                    }
                    is_retry = true;
                }
                result => return result.map_err(CommandError::from),
            }
        }
    }

    /// Makes the relay agree with the vault. Returns the device when it wants
    /// events, so that it needs a stream.
    async fn sync(&self) -> Result<Option<Session>, CommandError> {
        let _one_at_a_time = self.0.gate.lock().await;
        self.sync_locked().await
    }

    async fn sync_locked(&self) -> Result<Option<Session>, CommandError> {
        self.leave_other_relay().await?;
        let snapshot = self.snapshot().await?;
        let checked: Vec<_> = snapshot
            .endpoints
            .iter()
            .filter(|endpoint| endpoint.event_source == EventSource::CheckRequest)
            .map(|endpoint| endpoint.connection_id)
            .collect();
        self.0.state.retain_baselines(&checked);

        let needs_device = snapshot
            .endpoints
            .iter()
            .any(|endpoint| snapshot.is_wanted(endpoint));
        let has_subscriptions = snapshot
            .device
            .as_ref()
            .is_some_and(|device| !device.subscriptions.is_empty());
        if !needs_device && !has_subscriptions {
            return Ok(None);
        }

        let started = Instant::now();
        let result = self
            .with_device(|session| async move {
                // The state can be older than this attempt after a new
                // registration.
                let snapshot = self.snapshot().await.map_err(|_| RelayError::Failed)?;
                let before = session.device.clone();
                let mut session = session;
                let result = self.sync_device(&snapshot, &mut session).await;
                if session.device != before && result != Err(RelayError::Unauthenticated) {
                    self.save_device(&session.device)
                        .await
                        .map_err(|_| RelayError::Failed)?;
                }
                match result {
                    Ok(()) => {}
                    Err(error @ (RelayError::Unauthenticated | RelayError::Unreachable)) => {
                        return Err(error);
                    }
                    Err(error) => session.failure = Some(error.into()),
                }
                Ok(session)
            })
            .await;
        let logged = match &result {
            Ok(session) => session.failure.map_or(Ok(()), Err),
            Err(error) => Err(*error),
        };
        log_result(Operation::RelaySync, None, None, started, &logged);
        let session = result?;
        let snapshot = self.snapshot().await?;
        let has_active = snapshot
            .endpoints
            .iter()
            .any(|endpoint| snapshot.state(endpoint) == NotificationState::Active);
        match session.failure {
            Some(failure) if !has_active => Err(failure),
            _ => Ok(has_active.then_some(session)),
        }
    }

    /// Changes the device at the relay and in `session`. A failure of one
    /// endpoint does not stop the other ones.
    async fn sync_device(
        &self,
        snapshot: &Snapshot,
        Session { client, device, .. }: &mut Session,
    ) -> Result<(), RelayError> {
        let credential = device.credential.clone();
        let mut failure = None;
        let mut contacted = false;

        if let Some(token) = self.0.tokens.current()
            && device.push_token.as_ref() != Some(&token)
        {
            client.update_push_token(&credential, &token).await?;
            device.push_token = Some(token);
            contacted = true;
        }

        let wanted: Vec<_> = snapshot
            .endpoints
            .iter()
            .filter(|endpoint| snapshot.needs_subscription(endpoint, self.0.platform))
            .collect();
        // The relay limits the number of subscriptions, so remove some first.
        let unwanted: Vec<_> = device
            .subscriptions
            .iter()
            .filter(|id| wanted.iter().all(|endpoint| endpoint.endpoint_id != **id))
            .copied()
            .collect();
        for id in unwanted {
            match client.unsubscribe(&credential, id).await {
                Ok(()) | Err(RelayError::NotFound) => {
                    device.subscriptions.remove(&id);
                    contacted = true;
                }
                Err(error @ (RelayError::Unauthenticated | RelayError::Unreachable)) => {
                    return Err(error);
                }
                Err(error) => failure = failure.or(Some(error)),
            }
        }

        let is_stale =
            now_ms().saturating_sub(device.contacted_at_ms) >= CONTACT_INTERVAL_MS && !contacted;
        for (index, endpoint) in wanted.into_iter().enumerate() {
            let id = endpoint.endpoint_id;
            // A repeated subscription changes nothing, so it is also the
            // regular contact.
            if device.subscriptions.contains(&id) && !(is_stale && index == 0) {
                continue;
            }
            match client
                .subscribe(&credential, &endpoint.subscription_secret)
                .await
            {
                Ok(subscribed) if subscribed.endpoint_id == id => {
                    device.subscriptions.insert(id);
                    contacted = true;
                }
                // The secret selects another endpoint than the vault says.
                Ok(_) => failure = failure.or(Some(RelayError::Failed)),
                Err(RelayError::NotFound) => {
                    device.subscriptions.remove(&id);
                    device.missing.insert(id);
                    contacted = true;
                }
                Err(error @ (RelayError::Unauthenticated | RelayError::Unreachable)) => {
                    return Err(error);
                }
                Err(error) => failure = failure.or(Some(error)),
            }
        }
        device.missing.retain(|id| {
            snapshot
                .endpoints
                .iter()
                .any(|endpoint| endpoint.endpoint_id == *id)
        });
        if contacted {
            device.contacted_at_ms = now_ms();
        }
        failure.map_or(Ok(()), Err)
    }

    /// Runs a command of the frontend and logs its result.
    async fn logged<T>(
        &self,
        operation: Operation,
        connection_id: Option<Uuid>,
        work: impl Future<Output = Result<T, CommandError>>,
    ) -> Result<T, CommandError> {
        let started = Instant::now();
        let result = work.await;
        log_result(operation, None, connection_id, started, &result);
        result
    }

    pub async fn info(&self) -> Result<RelayInfo, CommandError> {
        self.logged(Operation::RelayRead, None, self.read_info())
            .await
    }

    async fn read_info(&self) -> Result<RelayInfo, CommandError> {
        let snapshot = self.snapshot().await?;
        let (connection, failure) = *self
            .0
            .connection
            .lock()
            .unwrap_or_else(PoisonError::into_inner);
        Ok(RelayInfo {
            address: snapshot.relay,
            is_default: snapshot.is_default,
            connection,
            failure,
        })
    }

    /// Selects a relay. `None` selects the default one.
    pub async fn select(&self, server: Option<ServerInput>) -> Result<RelayInfo, CommandError> {
        let work = async {
            let relay = match server.map(ServerInput::validated).transpose()? {
                None => None,
                Some(Server::Url {
                    url,
                    accept_insecure_http,
                }) => Some(RelayAddress {
                    url,
                    accept_insecure_http,
                }),
                Some(Server::Region { .. }) => return Err(CommandError::invalid(Field::Server)),
            };
            {
                let _one_at_a_time = self.0.gate.lock().await;
                self.update(move |contents, default| {
                    let settings = relay
                        .filter(|relay| relay != default)
                        .map(|relay| RelaySettingsBody { relay });
                    if contents.relay_settings() != settings.as_ref() {
                        contents.set_relay_settings(settings, now_ms());
                    }
                    Ok(())
                })
                .await?;
                self.leave_other_relay().await?;
            }
            self.wake();
            self.read_info().await
        };
        self.logged(Operation::RelayUpdate, None, work).await
    }

    pub async fn list(&self) -> Result<Vec<ConnectionNotifications>, CommandError> {
        let work = self.read(|contents, default| Ok(views(contents, default)));
        self.logged(Operation::NotificationsList, None, work).await
    }

    /// Turns the notifications of a connection on for this device. The first
    /// device creates the endpoint.
    pub async fn enable(
        &self,
        connection_id: Uuid,
        event_source: EventSource,
    ) -> Result<ConnectionNotifications, CommandError> {
        let work = async {
            let _one_at_a_time = self.0.gate.lock().await;
            let (service_id, existing) = self
                .read(move |contents, default| {
                    let service_id = find_connection(contents, connection_id)?.service_id;
                    Ok((service_id, view_of(contents, default, connection_id).ok()))
                })
                .await?;
            if !event_source.supports(service_id) {
                return Err(CommandError::invalid(Field::EventSource));
            }
            match existing {
                None => {
                    self.create_endpoint(connection_id, service_id, event_source)
                        .await?;
                }
                Some(existing)
                    if existing.event_source != event_source
                        || matches!(
                            existing.state,
                            NotificationState::Missing | NotificationState::OtherRelay
                        ) =>
                {
                    return Err(ErrorCode::NotificationsExist.into());
                }
                Some(_) => self.set_muted(connection_id, false).await?,
            }
            // A failure keeps the state `pending`, and the app tries again.
            let _ = self.sync_locked().await;
            self.read(move |contents, default| view_of(contents, default, connection_id))
                .await
        };
        let result = self
            .logged(Operation::NotificationsEnable, Some(connection_id), work)
            .await;
        if result.is_ok() {
            self.wake();
            if event_source == EventSource::CheckRequest {
                // The first check only remembers the problems that exist now.
                let relay = self.clone();
                tauri::async_runtime::spawn(async move { relay.check(connection_id).await });
            }
        }
        result
    }

    async fn create_endpoint(
        &self,
        connection_id: Uuid,
        service_id: ServiceId,
        event_source: EventSource,
    ) -> Result<(), CommandError> {
        self.leave_other_relay().await?;
        let (session, created) = self
            .with_device(|session| async move {
                let created = session
                    .client
                    .create_endpoint(
                        &session.device.credential,
                        service_id,
                        connection_id,
                        event_source,
                    )
                    .await?;
                Ok((session, created))
            })
            .await?;
        let CreatedEndpoint {
            endpoint_id,
            endpoint_secret,
            subscription_secret,
        } = created;
        let mut device = session.device.clone();
        device.subscriptions.insert(endpoint_id);
        device.contacted_at_ms = now_ms();
        let stored = self
            .update(move |contents, _| {
                // The user can delete the connection at the same time.
                find_connection(contents, connection_id)?;
                let now = now_ms();
                let body = KnownBody::NotificationEndpoint(Box::new(NotificationEndpointBody {
                    connection_id,
                    relay: device.relay.clone(),
                    endpoint_id,
                    event_source,
                    endpoint_secret,
                    subscription_secret,
                    registrations: Vec::new(),
                    created_at_ms: now,
                    extra: Map::new(),
                }));
                contents.put(Uuid::now_v7(), RecordScope::Synced, body, now);
                contents.set_relay_device(Some(device), now);
                Ok(())
            })
            .await;
        if stored.is_err() {
            // Nobody knows the secrets of this endpoint.
            let _ = session
                .client
                .delete_endpoint(&session.device.credential, endpoint_id)
                .await;
        }
        stored
    }

    async fn set_muted(&self, connection_id: Uuid, muted: bool) -> Result<(), CommandError> {
        self.update(move |contents, default| {
            let snapshot = Snapshot::new(contents, default);
            for endpoint in snapshot.of_connection(connection_id) {
                contents.set_muted(endpoint.endpoint_id, muted, now_ms());
            }
            Ok(())
        })
        .await
    }

    /// Turns the notifications of a connection off on this device only.
    pub async fn disable(
        &self,
        connection_id: Uuid,
    ) -> Result<ConnectionNotifications, CommandError> {
        let work = async {
            let _one_at_a_time = self.0.gate.lock().await;
            self.read(move |contents, default| {
                find_connection(contents, connection_id)?;
                view_of(contents, default, connection_id)
            })
            .await?;
            self.set_muted(connection_id, true).await?;
            // The app ignores the events from now on, also when the relay still
            // sends them.
            let _ = self.sync_locked().await;
            self.read(move |contents, default| view_of(contents, default, connection_id))
                .await
        };
        let result = self
            .logged(Operation::NotificationsDisable, Some(connection_id), work)
            .await;
        self.wake();
        result
    }

    /// Deletes the notifications of a connection for all devices, together with
    /// the registrations of the app at the service. The user confirmed
    /// `connection_name`.
    pub async fn delete(
        &self,
        connection_id: Uuid,
        connection_name: String,
    ) -> Result<DeletedNotifications, CommandError> {
        let _one_at_a_time = self.0.registrations.lock().await;
        self.delete_all(connection_id, connection_name).await
    }

    /// The caller holds the lock of the registrations.
    async fn delete_all(
        &self,
        connection_id: Uuid,
        connection_name: String,
    ) -> Result<DeletedNotifications, CommandError> {
        let work = async {
            let snapshot = self
                .read(move |contents, default| {
                    let connection = find_connection(contents, connection_id)?;
                    if connection.display_name != connection_name {
                        return Err(ErrorCode::ResourceChanged.into());
                    }
                    let snapshot = Snapshot::new(contents, default);
                    if snapshot.of_connection(connection_id).next().is_none() {
                        return Err(ErrorCode::NotificationsNotFound.into());
                    }
                    Ok(snapshot)
                })
                .await?;
            // The service calls the endpoint until the registration is gone.
            let remaining = self.unregister_all(connection_id).await?;
            let _one_at_a_time = self.0.gate.lock().await;
            // Without the relay, the endpoint stays there until every device
            // ended its subscription. This device does that later.
            let deleted = self.delete_endpoints(&snapshot, connection_id).await;
            self.update(move |contents, _| {
                let now = now_ms();
                let records: Vec<_> = contents
                    .endpoints()
                    .into_iter()
                    .filter(|(_, endpoint)| endpoint.connection_id == connection_id)
                    .map(|(id, endpoint)| (id, endpoint.endpoint_id))
                    .collect();
                for (id, endpoint_id) in records {
                    contents.delete(id, now);
                    contents.set_muted(endpoint_id, false, now);
                }
                if let Some(mut device) = contents.relay_device().cloned() {
                    device.subscriptions.retain(|id| !deleted.contains(id));
                    contents.set_relay_device(Some(device), now);
                }
                Ok(DeletedNotifications { remaining })
            })
            .await
        };
        let result = self
            .logged(Operation::NotificationsDelete, Some(connection_id), work)
            .await;
        self.wake();
        result
    }

    /// Returns the endpoints that the relay does not have any more.
    async fn delete_endpoints(&self, snapshot: &Snapshot, connection_id: Uuid) -> Vec<Uuid> {
        let mut deleted = Vec::new();
        let Some(device) = &snapshot.device else {
            return deleted;
        };
        let Ok(client) = self.client(&snapshot.relay) else {
            return deleted;
        };
        for endpoint in snapshot
            .of_connection(connection_id)
            .filter(|endpoint| endpoint.relay == snapshot.relay)
        {
            let id = endpoint.endpoint_id;
            // Only a subscribed device can delete an endpoint.
            if !device.subscriptions.contains(&id)
                && client
                    .subscribe(&device.credential, &endpoint.subscription_secret)
                    .await
                    .is_err()
            {
                continue;
            }
            if let Ok(()) | Err(RelayError::NotFound) =
                client.delete_endpoint(&device.credential, id).await
            {
                deleted.push(id);
            }
        }
        deleted
    }

    /// Stores the translated texts for the notifications of a check.
    pub async fn set_texts(&self, texts: NotificationTexts) -> Result<(), CommandError> {
        let relay = self.clone();
        let work = async {
            texts.validate()?;
            self.0
                .core
                .blocking(move |_| {
                    relay
                        .0
                        .state
                        .set_texts(&texts)
                        .map_err(|_| ErrorCode::StorageFailed.into())
                })
                .await
        };
        self.logged(Operation::NotificationTextsSet, None, work)
            .await
    }

    /// Handles a push. The host project calls this on a thread that can wait,
    /// also when the system started the app only for this message.
    #[cfg_attr(
        not(test),
        expect(
            dead_code,
            reason = "the mobile host projects do not receive pushes yet"
        )
    )]
    pub async fn receive_push(&self, data: &std::collections::HashMap<String, String>) {
        if let Some(check) = self.receive(Message::from_push(data)).await {
            self.check_all(check).await;
        }
    }

    /// Handles an event. Returns a check request that the app did not handle
    /// before, because a check can take longer than the caller can wait.
    async fn receive(&self, message: Message) -> Option<CheckRequest> {
        match message {
            Message::Event(event) => {
                self.show_event(event).await;
                None
            }
            Message::Check(check) => self.claim(check.check_id).await.then_some(check),
            Message::Keepalive => None,
            Message::Unknown => {
                tracing::warn!("ignored an unreadable message of the relay");
                None
            }
        }
    }

    async fn claim(&self, id: Uuid) -> bool {
        let relay = self.clone();
        self.0
            .core
            .blocking(move |_| Ok(relay.0.state.claim(id)))
            .await
            .unwrap_or(false)
    }

    async fn show_event(&self, event: Event) {
        if self.0.platform.shows_events() || !self.claim(event.event_id).await {
            return;
        }
        let connection_id = event.connection_id;
        let started = Instant::now();
        let name = self
            .read(move |contents, default| {
                let snapshot = Snapshot::new(contents, default);
                let is_wanted = snapshot
                    .of_connection(connection_id)
                    .any(|endpoint| snapshot.is_wanted(endpoint));
                if !is_wanted {
                    return Err(ErrorCode::NotificationsNotFound.into());
                }
                let connection = find_connection(contents, connection_id)?;
                Ok((connection.service_id, connection.display_name.clone()))
            })
            .await;
        let service_id = name.as_ref().ok().map(|(service_id, _)| *service_id);
        let result = match name {
            Ok((_, name)) => self.show(event.title, name).await,
            Err(error) => Err(error),
        };
        // The relay can send the event again after a temporary failure.
        if let Err(error) = &result
            && error.code != ErrorCode::NotificationsNotFound
        {
            self.0.state.release(event.event_id);
        }
        log_result(
            Operation::NotificationShow,
            service_id,
            Some(connection_id),
            started,
            &result,
        );
    }

    async fn show(&self, title: String, body: String) -> Result<(), CommandError> {
        let relay = self.clone();
        self.0
            .core
            .blocking(move |_| {
                relay
                    .0
                    .notifier
                    .show(LocalNotification { title, body })
                    .map_err(|_| ErrorCode::Internal.into())
            })
            .await
    }

    async fn check_all(&self, check: CheckRequest) {
        for connection_id in check.connection_ids {
            self.check(connection_id).await;
        }
    }

    /// Reads the service of a connection and shows each new problem.
    async fn check(&self, connection_id: Uuid) {
        let _one_at_a_time = self.0.checks.lock().await;
        let started = Instant::now();
        // The relay must not choose what the app reads.
        let connection = self.checked_connection(connection_id).await;
        let service_id = connection.as_ref().ok().map(|(service_id, _)| *service_id);
        let result = match connection {
            Ok((service_id, _)) => self.check_service(connection_id, service_id).await,
            Err(error) => Err(error),
        };
        log_result(
            Operation::NotificationCheck,
            service_id,
            Some(connection_id),
            started,
            &result,
        );
    }

    /// Returns the service and the name of a connection that has check requests
    /// on this device.
    async fn checked_connection(
        &self,
        connection_id: Uuid,
    ) -> Result<(ServiceId, String), CommandError> {
        self.read(move |contents, default| {
            let snapshot = Snapshot::new(contents, default);
            let is_wanted = snapshot.of_connection(connection_id).any(|endpoint| {
                endpoint.event_source == EventSource::CheckRequest && snapshot.is_wanted(endpoint)
            });
            if !is_wanted {
                return Err(ErrorCode::NotificationsNotFound.into());
            }
            let connection = find_connection(contents, connection_id)?;
            Ok((connection.service_id, connection.display_name.clone()))
        })
        .await
    }

    async fn check_service(
        &self,
        connection_id: Uuid,
        service_id: ServiceId,
    ) -> Result<(), CommandError> {
        let last = self.0.state.baseline(connection_id);
        let checked = check::check(&self.0.core, connection_id, service_id, last).await?;
        // The user can turn the notifications off during the requests.
        let (_, name) = self.checked_connection(connection_id).await?;
        let texts = self.0.state.texts();
        let hidden = checked.problems.len().saturating_sub(MAX_PROBLEMS);
        if hidden > 0 {
            tracing::warn!(hidden, "a check found too many problems");
        }
        let mut baseline = checked.baseline;
        let mut failure = None;
        for problem in checked.problems.into_iter().take(MAX_PROBLEMS) {
            if failure.is_none() {
                let body = texts
                    .as_ref()
                    .map_or_else(|| name.clone(), |texts| problem.kind.text(texts).to_owned());
                failure = self.show(problem.resource, body).await.err();
            }
            // The next check then finds the problem again.
            if failure.is_some() {
                baseline.restore(problem.previous);
            }
        }
        // When the app cannot store the result, the problems appear again after
        // the next check.
        let stored = self.0.state.set_baseline(connection_id, &baseline);
        failure.map_or(Ok(()), Err)?;
        stored.map_err(|_| ErrorCode::StorageFailed)?;
        checked.failure.map_or(Ok(()), Err)
    }

    /// Takes the lock for the stream. `None` means that another process of the
    /// app has it.
    fn lock_stream(&self) -> Option<Option<File>> {
        let Ok(file) = File::options()
            .create(true)
            .truncate(false)
            .write(true)
            .open(&self.0.lock_file)
        else {
            // Two streams only end each other, so go on without the lock.
            return Some(None);
        };
        match file.try_lock() {
            Err(std::fs::TryLockError::WouldBlock) => None,
            // A platform without file locks runs one app process.
            _ => Some(Some(file)),
        }
    }
}
