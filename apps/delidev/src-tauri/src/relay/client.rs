// SPDX-License-Identifier: Apache-2.0

//! A client for the Connect RPCs of the relay with the JSON codec.
//!
//! - Schema: `protos/delino/delidev/v1/relay.proto`
//! - Protocol: <https://connectrpc.com/docs/protocol/>
//!
//! The JSON mapping of Protocol Buffers omits fields with a default value, so
//! every response type accepts absent fields. It ignores unknown fields.

use std::time::Duration;

use reqwest::{Method, StatusCode, header::CONTENT_TYPE};
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use tokio::time::timeout;
use uuid::Uuid;

use super::{
    EventSource, Platform,
    message::{CheckRequest, Event, Message},
};
use crate::{
    error::{CommandError, ErrorCode},
    http::{Body, Endpoint, HttpClient, Request, classify},
    secret::Secret,
    service::ServiceId,
};

const SERVICE: &str = "delino.delidev.v1.RelayService";
/// The relay ends a stream before 14 minutes.
const STREAM_TIME: Duration = Duration::from_secs(16 * 60);
/// Far above an event and above a check request for every subscription.
const MAX_MESSAGE_BYTES: usize = 256 * 1024;
const ENVELOPE_BYTES: usize = 5;
const FLAG_COMPRESSED: u8 = 1;
const FLAG_END: u8 = 2;

/// Why a call failed. The text of the relay is not part of it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RelayError {
    /// No answer, or an answer that the relay is not available now.
    Unreachable,
    /// The relay does not know the device credential.
    Unauthenticated,
    NotFound,
    /// A limit of the relay.
    Limited,
    /// The relay rejected the call, or its answer has another format.
    Failed,
}

impl From<RelayError> for CommandError {
    fn from(error: RelayError) -> Self {
        match error {
            RelayError::Unreachable => ErrorCode::RelayUnreachable,
            RelayError::Limited => ErrorCode::RelayLimited,
            _ => ErrorCode::RelayFailed,
        }
        .into()
    }
}

impl RelayError {
    /// A failure of the HTTP client before a complete answer.
    fn transport(error: CommandError) -> Self {
        match error.code {
            ErrorCode::Unreachable | ErrorCode::TimedOut | ErrorCode::TlsFailed => {
                Self::Unreachable
            }
            _ => Self::Failed,
        }
    }

    fn named(code: &str) -> Self {
        match code {
            "unauthenticated" => Self::Unauthenticated,
            "not_found" => Self::NotFound,
            "resource_exhausted" => Self::Limited,
            // A newer stream of the same device ends the older one with
            // `aborted`.
            "aborted" | "canceled" | "deadline_exceeded" | "unavailable" => Self::Unreachable,
            _ => Self::Failed,
        }
    }

    /// Reads the failure of a response. Without an error of the protocol, the
    /// answer comes from something in front of the relay. It says nothing about
    /// the credential or an endpoint then.
    fn from_response(status: StatusCode, error: Option<WireError>) -> Self {
        match (error, status.as_u16()) {
            (Some(error), _) => Self::named(&error.code),
            (None, 429 | 502..=504) => Self::Unreachable,
            _ => Self::Failed,
        }
    }
}

#[derive(Deserialize)]
struct WireError {
    code: String,
}

/// The last message of a stream.
#[derive(Deserialize)]
struct EndStream {
    #[serde(default)]
    error: Option<WireError>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RegisteredDevice {
    pub device_id: Uuid,
    pub device_credential: Secret,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CreatedEndpoint {
    pub endpoint_id: Uuid,
    pub endpoint_secret: Secret,
    pub subscription_secret: Secret,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SubscribedEndpoint {
    pub endpoint_id: Uuid,
    pub connection_id: Uuid,
}

/// Every response without content that the app reads.
#[derive(Deserialize)]
struct Nothing {}

/// The value of the `Service` enum.
fn wire_service(service_id: ServiceId) -> String {
    format!("SERVICE_{}", service_id.as_str().to_ascii_uppercase())
}

impl Platform {
    const fn wire(self) -> &'static str {
        match self {
            Self::Ios => "PLATFORM_IOS",
            Self::Android => "PLATFORM_ANDROID",
            Self::Macos => "PLATFORM_MACOS",
            Self::Windows => "PLATFORM_WINDOWS",
            Self::Linux => "PLATFORM_LINUX",
        }
    }
}

impl EventSource {
    const fn wire(self) -> &'static str {
        match self {
            Self::Webhook => "EVENT_SOURCE_WEBHOOK",
            Self::CheckRequest => "EVENT_SOURCE_CHECK_REQUEST",
        }
    }
}

#[derive(Clone)]
pub struct RelayClient {
    http: HttpClient,
    endpoint: Endpoint,
}

type Result<T> = std::result::Result<T, RelayError>;

impl RelayClient {
    pub fn new(http: HttpClient, endpoint: Endpoint) -> Self {
        Self { http, endpoint }
    }

    fn request<'a>(
        &self,
        method: &str,
        credential: Option<&'a Secret>,
        body: Body,
    ) -> Result<Request<'a>> {
        Ok(Request {
            method: Method::POST,
            url: self
                .endpoint
                .path(&[SERVICE, method])
                .map_err(|_| RelayError::Failed)?,
            allow_http: self.endpoint.allow_http,
            credential,
            body: Some(body),
        })
    }

    async fn call<T: DeserializeOwned>(
        &self,
        method: &str,
        credential: Option<&Secret>,
        message: Value,
    ) -> Result<T> {
        let request = self.request(method, credential, Body::Rpc(message))?;
        let answer = self
            .http
            .send_any(request)
            .await
            .map_err(RelayError::transport)?;
        if answer.status != StatusCode::OK {
            return Err(RelayError::from_response(
                answer.status,
                answer.response.json().ok(),
            ));
        }
        answer.response.json().map_err(|_| RelayError::Failed)
    }

    pub async fn register_device(
        &self,
        platform: Platform,
        push_token: Option<&Secret>,
    ) -> Result<RegisteredDevice> {
        let token = push_token.map_or("", Secret::expose);
        let message = json!({ "platform": platform.wire(), "pushToken": token });
        let device: RegisteredDevice = self.call("RegisterDevice", None, message).await?;
        // The credential must fit in a header.
        let credential = device.device_credential.expose();
        if credential.is_empty() || !credential.bytes().all(|byte| byte.is_ascii_graphic()) {
            return Err(RelayError::Failed);
        }
        Ok(device)
    }

    pub async fn update_push_token(&self, credential: &Secret, token: &Secret) -> Result<()> {
        let message = json!({ "pushToken": token.expose() });
        self.call("UpdatePushToken", Some(credential), message)
            .await
            .map(|Nothing {}| ())
    }

    pub async fn delete_device(&self, credential: &Secret) -> Result<()> {
        self.call("DeleteDevice", Some(credential), json!({}))
            .await
            .map(|Nothing {}| ())
    }

    pub async fn create_endpoint(
        &self,
        credential: &Secret,
        service_id: ServiceId,
        connection_id: Uuid,
        event_source: EventSource,
    ) -> Result<CreatedEndpoint> {
        let message = json!({
            "service": wire_service(service_id),
            "connectionId": connection_id,
            "eventSource": event_source.wire(),
        });
        self.call("CreateEndpoint", Some(credential), message).await
    }

    /// A repeated call has no effect.
    pub async fn subscribe(
        &self,
        credential: &Secret,
        subscription_secret: &Secret,
    ) -> Result<SubscribedEndpoint> {
        let message = json!({ "subscriptionSecret": subscription_secret.expose() });
        self.call("SubscribeEndpoint", Some(credential), message)
            .await
    }

    pub async fn unsubscribe(&self, credential: &Secret, endpoint_id: Uuid) -> Result<()> {
        let message = json!({ "endpointId": endpoint_id });
        self.call("UnsubscribeEndpoint", Some(credential), message)
            .await
            .map(|Nothing {}| ())
    }

    pub async fn delete_endpoint(&self, credential: &Secret, endpoint_id: Uuid) -> Result<()> {
        let message = json!({ "endpointId": endpoint_id });
        self.call("DeleteEndpoint", Some(credential), message)
            .await
            .map(|Nothing {}| ())
    }

    /// Opens the stream of a desktop device. `idle` is the longest time
    /// without a message.
    pub async fn watch(&self, credential: &Secret, idle: Duration) -> Result<EventStream> {
        let request = self.request(
            "WatchEvents",
            Some(credential),
            Body::RpcStream(envelope(0, b"{}")),
        )?;
        let mut response = self
            .http
            .open(request, STREAM_TIME)
            .await
            .map_err(RelayError::transport)?;
        let is_stream = response
            .headers()
            .get(CONTENT_TYPE)
            .and_then(|value| value.to_str().ok())
            .is_some_and(|value| value.starts_with("application/connect+json"));
        if response.status() == StatusCode::OK && is_stream {
            return Ok(EventStream {
                response,
                buffer: Vec::new(),
                idle,
            });
        }

        // The relay answers in the stream also when it rejects the call, so
        // this response has another format.
        let mut body = Vec::new();
        while let Ok(Ok(Some(chunk))) = timeout(idle, response.chunk()).await {
            body.extend_from_slice(&chunk);
            if body.len() > MAX_MESSAGE_BYTES {
                break;
            }
        }
        Err(RelayError::from_response(
            response.status(),
            serde_json::from_slice(&body).ok(),
        ))
    }
}

fn envelope(flags: u8, message: &[u8]) -> Vec<u8> {
    let length = u32::try_from(message.len()).unwrap_or(u32::MAX);
    [&[flags][..], &length.to_be_bytes(), message].concat()
}

/// The open `WatchEvents` call.
pub struct EventStream {
    response: reqwest::Response,
    /// Bytes that are not a complete message yet.
    buffer: Vec<u8>,
    idle: Duration,
}

impl EventStream {
    /// Returns the next message, or `None` at the regular end of the stream.
    ///
    /// The caller can drop the future and call this again. No byte is lost,
    /// because the bytes go to the buffer as soon as they arrive.
    pub async fn next(&mut self) -> Result<Option<Message>> {
        loop {
            if let Some((flags, message)) = self.take_message()? {
                return if flags & FLAG_END == 0 {
                    Ok(Some(parse_message(&message)))
                } else {
                    let end: EndStream =
                        serde_json::from_slice(&message).map_err(|_| RelayError::Failed)?;
                    match end.error {
                        None => Ok(None),
                        Some(error) => Err(RelayError::named(&error.code)),
                    }
                };
            }
            let chunk = timeout(self.idle, self.response.chunk())
                .await
                .map_err(|_| RelayError::Unreachable)?
                .map_err(|error| RelayError::transport(classify(error)))?;
            match chunk {
                Some(chunk) => self.buffer.extend_from_slice(&chunk),
                // Without the last message, the connection broke.
                None => return Err(RelayError::Unreachable),
            }
        }
    }

    fn take_message(&mut self) -> Result<Option<(u8, Vec<u8>)>> {
        let Some((header, rest)) = self.buffer.split_first_chunk::<ENVELOPE_BYTES>() else {
            return Ok(None);
        };
        let [flags, length @ ..] = *header;
        let length = u32::from_be_bytes(length) as usize;
        // The app does not offer a compression.
        if flags & FLAG_COMPRESSED != 0 || length > MAX_MESSAGE_BYTES {
            return Err(RelayError::Failed);
        }
        let Some(message) = rest.get(..length).map(<[u8]>::to_vec) else {
            return Ok(None);
        };
        self.buffer.drain(..ENVELOPE_BYTES + length);
        Ok(Some((flags, message)))
    }
}

/// A message of a newer relay must not end the stream, so an unreadable one is
/// only `Unknown`.
fn parse_message(bytes: &[u8]) -> Message {
    #[derive(Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct WatchEventsResponse {
        keepalive: Option<Nothing>,
        event: Option<Event>,
        check_request: Option<CheckRequest>,
    }

    match serde_json::from_slice(bytes) {
        Ok(WatchEventsResponse {
            event: Some(event), ..
        }) => Message::Event(event),
        Ok(WatchEventsResponse {
            check_request: Some(check),
            ..
        }) => Message::Check(check),
        Ok(WatchEventsResponse {
            keepalive: Some(Nothing {}),
            ..
        }) => Message::Keepalive,
        _ => Message::Unknown,
    }
}

/// The address of a relay in the vault and in the results of the commands.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RelayAddress {
    /// Ends with a slash.
    pub url: url::Url,
    /// The user accepted that HTTP does not protect the requests. Always
    /// `false` for an HTTPS URL.
    #[serde(default)]
    pub accept_insecure_http: bool,
}

impl From<&Endpoint> for RelayAddress {
    fn from(endpoint: &Endpoint) -> Self {
        Self {
            url: endpoint.url.clone(),
            accept_insecure_http: endpoint.allow_http && endpoint.url.scheme() == "http",
        }
    }
}

impl From<&RelayAddress> for Endpoint {
    fn from(address: &RelayAddress) -> Self {
        Self {
            url: address.url.clone(),
            allow_http: address.accept_insecure_http,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        http::{
            Limits,
            testing::{Fixture, ok, respond},
        },
        relay::testing::{ID, frame},
    };

    const IDLE: Duration = Duration::from_millis(500);

    fn client(fixture: &Fixture) -> RelayClient {
        let limits = Limits {
            connect_timeout: Duration::from_secs(5),
            total_timeout: Duration::from_secs(5),
            ..Limits::default()
        };
        RelayClient::new(
            HttpClient::new(limits).unwrap(),
            Endpoint {
                url: fixture.url.clone(),
                allow_http: true,
            },
        )
    }

    fn run<T>(future: impl Future<Output = T>) -> T {
        tauri::async_runtime::block_on(future)
    }

    fn stream(frames: &[String]) -> String {
        format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/connect+json\r\nConnection: \
             close\r\n\r\n{}",
            frames.concat()
        )
    }

    /// Reads a stream until it ends.
    fn watch(response: String) -> (Vec<Message>, Result<()>) {
        let fixture = Fixture::new(vec![response]);
        run(async {
            let mut messages = Vec::new();
            let mut stream = match client(&fixture).watch(&Secret::new("device"), IDLE).await {
                Ok(stream) => stream,
                Err(error) => return (messages, Err(error)),
            };
            loop {
                match stream.next().await {
                    Ok(Some(message)) => messages.push(message),
                    Ok(None) => return (messages, Ok(())),
                    Err(error) => return (messages, Err(error)),
                }
            }
        })
    }

    #[test]
    fn calls_use_the_json_codec_and_the_device_credential() {
        let fixture = Fixture::new(vec![
            ok(json!({ "deviceId": ID, "deviceCredential": "device" })),
            ok(json!({ "endpointId": ID, "endpointSecret": "e", "subscriptionSecret": "s" })),
            ok(json!({})),
        ]);
        let client = client(&fixture);
        let id = Uuid::parse_str(ID).unwrap();

        run(async {
            let device = client.register_device(Platform::Linux, None).await.unwrap();
            let credential = device.device_credential;
            client
                .create_endpoint(
                    &credential,
                    ServiceId::SearchConsole,
                    id,
                    EventSource::CheckRequest,
                )
                .await
                .unwrap();
            client.delete_endpoint(&credential, id).await.unwrap();
        });

        let received = fixture.received();
        let path = "POST /delino.delidev.v1.RelayService";
        assert_eq!(received[0].line, format!("{path}/RegisterDevice"));
        assert_eq!(received[0].authorization, None);
        assert_eq!(
            serde_json::from_str::<Value>(&received[0].body).unwrap(),
            json!({ "platform": "PLATFORM_LINUX", "pushToken": "" })
        );
        assert_eq!(received[1].line, format!("{path}/CreateEndpoint"));
        assert_eq!(received[1].authorization.as_deref(), Some("Bearer device"));
        assert_eq!(
            serde_json::from_str::<Value>(&received[1].body).unwrap(),
            json!({
                "service": "SERVICE_SEARCH_CONSOLE",
                "connectionId": ID,
                "eventSource": "EVENT_SOURCE_CHECK_REQUEST",
            })
        );
        assert_eq!(received[2].line, format!("{path}/DeleteEndpoint"));
    }

    #[test]
    fn only_an_error_of_the_protocol_ends_a_credential() {
        let error = |code: &str| json!({ "code": code, "message": "text" }).to_string();
        for (status, body, expected) in [
            (401, error("unauthenticated"), RelayError::Unauthenticated),
            (404, error("not_found"), RelayError::NotFound),
            (429, error("resource_exhausted"), RelayError::Limited),
            (503, error("unavailable"), RelayError::Unreachable),
            (400, error("invalid_argument"), RelayError::Failed),
            (401, String::new(), RelayError::Failed),
            (404, "<html>".to_owned(), RelayError::Failed),
            (502, String::new(), RelayError::Unreachable),
            (307, String::new(), RelayError::Failed),
            (200, "<html>".to_owned(), RelayError::Failed),
        ] {
            let fixture = Fixture::new(vec![respond(status, &[], &body)]);
            let result = run(client(&fixture).delete_device(&Secret::new("device")));
            assert_eq!(result, Err(expected), "{status} {body}");
        }
    }

    #[test]
    fn an_unusable_device_credential_is_a_failure() {
        for credential in ["", "two words"] {
            let fixture = Fixture::new(vec![ok(
                json!({ "deviceId": ID, "deviceCredential": credential }),
            )]);
            let result = run(client(&fixture).register_device(Platform::Linux, None));
            assert_eq!(result.err(), Some(RelayError::Failed));
        }
    }

    #[test]
    fn a_stream_returns_messages_until_its_end() {
        let event = json!({ "event": {
            "eventId": ID,
            "service": "SERVICE_SENTRY",
            "connectionId": ID,
            "eventType": 99,
            "title": "Broken",
            "receivedAt": "2026-12-25T00:00:00Z",
        } });
        let check = json!({ "checkRequest": { "checkId": ID, "connectionIds": [ID] } });

        let (messages, end) = watch(stream(&[
            frame(0, &json!({ "keepalive": {} })),
            frame(0, &event),
            frame(0, &check),
            frame(0, &json!({ "future": {} })),
            frame(0, &json!({ "event": { "eventId": "not an ID" } })),
            frame(2, &json!({ "metadata": {} })),
        ]));

        assert_eq!(end, Ok(()));
        assert_eq!(messages.len(), 5);
        assert_eq!(messages[0], Message::Keepalive);
        assert!(matches!(&messages[1], Message::Event(event) if event.title == "Broken"));
        assert!(matches!(&messages[2], Message::Check(check) if check.connection_ids.len() == 1));
        assert_eq!(messages[3..], [Message::Unknown, Message::Unknown]);
    }

    #[test]
    fn a_broken_stream_is_a_failure() {
        let keepalive = frame(0, &json!({ "keepalive": {} }));
        let error = |code: &str| frame(2, &json!({ "error": { "code": code } }));
        for (frames, expected) in [
            (vec![keepalive.clone()], RelayError::Unreachable),
            (vec![keepalive[..7].to_owned()], RelayError::Unreachable),
            (vec![error("unauthenticated")], RelayError::Unauthenticated),
            (vec![error("aborted")], RelayError::Unreachable),
            (vec![frame(1, &json!({}))], RelayError::Failed),
            (vec!["\0\x7f\0\0\0".to_owned()], RelayError::Failed),
            (vec![frame(2, &json!("end"))], RelayError::Failed),
        ] {
            assert_eq!(watch(stream(&frames)).1, Err(expected), "{frames:?}");
        }
        assert_eq!(
            watch(respond(200, &["Content-Type: text/html"], "<html>")).1,
            Err(RelayError::Failed)
        );
        assert_eq!(watch(respond(503, &[], "")).1, Err(RelayError::Unreachable));
    }

    #[test]
    fn a_silent_stream_ends() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}/", listener.local_addr().unwrap());
        std::thread::spawn(move || {
            let (mut connection, _) = listener.accept().unwrap();
            crate::http::testing::read_request(&connection);
            let start = stream(&[]);
            std::io::Write::write_all(&mut connection, start.as_bytes()).unwrap();
            std::thread::sleep(Duration::from_secs(5));
        });
        let client = RelayClient::new(
            HttpClient::new(Limits::default()).unwrap(),
            Endpoint {
                url: url.parse().unwrap(),
                allow_http: true,
            },
        );

        let result = run(async {
            let mut stream = client.watch(&Secret::new("device"), IDLE).await.unwrap();
            stream.next().await
        });

        assert_eq!(result, Err(RelayError::Unreachable));
    }
}
