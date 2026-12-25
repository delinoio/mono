// SPDX-License-Identifier: Apache-2.0

//! A small relay with the behavior of the relay contract, and a device for it.

use std::{
    collections::{HashMap, HashSet, VecDeque},
    io::Write,
    net::{TcpListener, TcpStream},
    sync::{Arc, Mutex},
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use url::Url;
use uuid::Uuid;

use super::{NotificationTexts, Platform, PushTokens, Relay, Timing};
use crate::{
    core::testing::TestCore,
    http::testing::{read_request, respond},
    notifier::testing::MemoryNotifier,
    secret::Secret,
    service::ServiceId,
};

pub const ID: &str = "01930000-0000-7000-8000-000000000001";

/// One enveloped message. Spaces after the JSON text keep every byte of the
/// length below 128, so that the envelope is valid text.
pub fn frame(flags: u8, message: &Value) -> String {
    let mut text = message.to_string();
    while text.len() % 256 > 127 {
        text.push(' ');
    }
    let length = u32::try_from(text.len()).unwrap().to_be_bytes();
    let header = [&[flags][..], &length].concat();
    String::from_utf8(header).unwrap() + &text
}

pub fn texts() -> NotificationTexts {
    let text = |value: &str| value.to_owned();
    NotificationTexts {
        sitemap_errors: text("sitemap errors"),
        sitemap_warnings: text("sitemap warnings"),
        project_healthy: text("healthy"),
        project_unhealthy: text("unhealthy"),
        project_inactive: text("inactive"),
        project_failed: text("failed"),
        project_removed: text("removed"),
    }
}

#[derive(Default)]
pub struct PushTokenFixture(pub Mutex<Option<&'static str>>);

impl PushTokens for PushTokenFixture {
    fn current(&self) -> Option<Secret> {
        self.0.lock().unwrap().map(Secret::new)
    }
}

#[derive(Default)]
struct State {
    /// Credentials of the devices.
    devices: HashSet<String>,
    /// Subscription secrets with the endpoint and its connection.
    endpoints: HashMap<String, (String, String)>,
    /// Device credentials with endpoint IDs.
    subscriptions: HashSet<(String, String)>,
    /// Names and bodies of the calls.
    calls: Vec<(String, Value)>,
    /// Answers in place of the regular ones.
    failures: VecDeque<(&'static str, u16, &'static str)>,
    streams: Vec<TcpStream>,
}

/// The relay. It answers every connection on a thread of its own.
#[derive(Clone)]
pub struct RelayFixture {
    pub url: Url,
    state: Arc<Mutex<State>>,
}

impl RelayFixture {
    pub fn new() -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let fixture = Self {
            url: format!("http://{}/", listener.local_addr().unwrap())
                .parse()
                .unwrap(),
            state: Arc::default(),
        };
        let relay = fixture.clone();
        thread::spawn(move || {
            for connection in listener.incoming() {
                let relay = relay.clone();
                thread::spawn(move || relay.answer(connection.unwrap()));
            }
        });
        fixture
    }

    fn answer(&self, mut connection: TcpStream) {
        let request = read_request(&connection);
        let method = request.line.rsplit('/').next().unwrap().to_owned();
        let credential = request
            .authorization
            .and_then(|value| value.strip_prefix("Bearer ").map(str::to_owned))
            .unwrap_or_default();
        let mut state = self.state.lock().unwrap();
        if method == "WatchEvents" {
            state.calls.push((method, Value::Null));
            let is_known = state.devices.contains(&credential);
            let first = if is_known {
                frame(0, &json!({ "keepalive": {} }))
            } else {
                frame(2, &json!({ "error": { "code": "unauthenticated" } }))
            };
            let start = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/connect+json\r\nConnection: \
                 close\r\n\r\n{first}"
            );
            connection.write_all(start.as_bytes()).unwrap();
            if is_known {
                state.streams.push(connection);
            }
            return;
        }

        let body: Value = serde_json::from_str(&request.body).unwrap();
        state.calls.push((method.clone(), body.clone()));
        let failure = state
            .failures
            .iter()
            .position(|(name, ..)| *name == method)
            .and_then(|index| state.failures.remove(index));
        let answer = match failure {
            Some((_, status, code)) => Err((status, code)),
            None => state.handle(&method, &credential, &body),
        };
        drop(state);
        let response = match answer {
            Ok(body) => respond(200, &[], &body.to_string()),
            Err((status, code)) => {
                let body = json!({ "code": code, "message": "secret text" });
                respond(status, &[], &body.to_string())
            }
        };
        let _ = connection.write_all(response.as_bytes());
    }

    /// The next call of `method` fails.
    pub fn fail(&self, method: &'static str, status: u16, code: &'static str) {
        let mut state = self.state.lock().unwrap();
        state.failures.push_back((method, status, code));
    }

    pub fn calls(&self) -> Vec<String> {
        let state = self.state.lock().unwrap();
        state
            .calls
            .iter()
            .map(|(method, _)| method.clone())
            .collect()
    }

    pub fn count(&self, method: &str) -> usize {
        self.calls().iter().filter(|call| *call == method).count()
    }

    pub fn endpoint_count(&self) -> usize {
        self.state.lock().unwrap().endpoints.len()
    }

    pub fn subscription_count(&self) -> usize {
        self.state.lock().unwrap().subscriptions.len()
    }

    /// Forgets all devices, as after 180 days without contact.
    pub fn forget_devices(&self) {
        let mut state = self.state.lock().unwrap();
        state.devices.clear();
        state.subscriptions.clear();
    }

    pub fn forget_endpoints(&self) {
        let mut state = self.state.lock().unwrap();
        state.endpoints.clear();
        state.subscriptions.clear();
    }

    /// Sends a message to the last stream.
    pub fn send(&self, message: &Value) {
        let mut state = self.state.lock().unwrap();
        let stream = state.streams.last_mut().unwrap();
        stream.write_all(frame(0, message).as_bytes()).unwrap();
    }

    pub fn send_event(&self, id: Uuid, connection_id: Uuid, title: &str) {
        self.send(&json!({ "event": {
            "eventId": id,
            "service": "SERVICE_SENTRY",
            "connectionId": connection_id,
            "eventType": "EVENT_TYPE_ISSUE_ALERT",
            "title": title,
            "receivedAt": "2026-12-25T00:00:00Z",
        } }));
    }

    /// Ends every stream without the last message.
    pub fn break_streams(&self) {
        self.state.lock().unwrap().streams.clear();
    }
}

impl State {
    fn handle(
        &mut self,
        method: &str,
        credential: &str,
        body: &Value,
    ) -> Result<Value, (u16, &'static str)> {
        let text = |key: &str| body[key].as_str().unwrap_or_default().to_owned();
        if method == "RegisterDevice" {
            let credential = format!("device-{}", self.devices.len() + 1);
            self.devices.insert(credential.clone());
            return Ok(json!({ "deviceId": Uuid::now_v7(), "deviceCredential": credential }));
        }
        if !self.devices.contains(credential) {
            return Err((401, "unauthenticated"));
        }
        let credential = credential.to_owned();
        let not_found = (404, "not_found");
        match method {
            "CreateEndpoint" => {
                let id = Uuid::now_v7().to_string();
                let secret = format!("subscription-{id}");
                self.endpoints
                    .insert(secret.clone(), (id.clone(), text("connectionId")));
                self.subscriptions.insert((credential, id.clone()));
                Ok(json!({
                    "endpointId": id,
                    "endpointSecret": format!("endpoint-{id}"),
                    "subscriptionSecret": secret,
                }))
            }
            "SubscribeEndpoint" => {
                let (id, connection_id) = self
                    .endpoints
                    .get(&text("subscriptionSecret"))
                    .cloned()
                    .ok_or(not_found)?;
                self.subscriptions.insert((credential, id.clone()));
                Ok(json!({ "endpointId": id, "connectionId": connection_id }))
            }
            "UnsubscribeEndpoint" | "DeleteEndpoint" => {
                let id = text("endpointId");
                if !self.subscriptions.remove(&(credential, id.clone())) {
                    return Err(not_found);
                }
                if method == "DeleteEndpoint" {
                    self.subscriptions.retain(|(_, other)| *other != id);
                }
                if self.subscriptions.iter().all(|(_, other)| *other != id) {
                    self.endpoints.retain(|_, (other, _)| *other != id);
                }
                Ok(json!({}))
            }
            "DeleteDevice" => {
                self.devices.remove(&credential);
                self.subscriptions.retain(|(other, _)| *other != credential);
                Ok(json!({}))
            }
            "UpdatePushToken" => Ok(json!({})),
            _ => Err((501, "unimplemented")),
        }
    }
}

/// An installation with one connection.
pub struct TestDevice {
    pub test: TestCore,
    pub relay: Relay,
    pub notifier: Arc<MemoryNotifier>,
    pub tokens: Arc<PushTokenFixture>,
}

impl TestDevice {
    pub fn new(service_id: ServiceId, service: &Url, relay: &RelayFixture) -> Self {
        Self::on(Platform::Linux, service_id, service, relay)
    }

    pub fn on(
        platform: Platform,
        service_id: ServiceId,
        service: &Url,
        relay: &RelayFixture,
    ) -> Self {
        let test = TestCore::with_relay(service_id, service, &relay.url);
        let notifier = Arc::new(MemoryNotifier::default());
        let tokens = Arc::new(PushTokenFixture::default());
        let relay = Relay::new(
            test.core.clone(),
            test.directory.0.clone(),
            platform,
            tokens.clone(),
            notifier.clone(),
            Timing {
                min_delay: Duration::from_millis(10),
                max_delay: Duration::from_millis(50),
                stable: Duration::from_secs(60),
                idle: Duration::from_secs(10),
            },
        );
        Self {
            test,
            relay,
            notifier,
            tokens,
        }
    }
}

/// Waits until `condition` is true.
pub fn eventually(what: &str, condition: impl Fn() -> bool) {
    let end = Instant::now() + Duration::from_secs(20);
    while !condition() {
        assert!(Instant::now() < end, "timed out: {what}");
        thread::sleep(Duration::from_millis(5));
    }
}
