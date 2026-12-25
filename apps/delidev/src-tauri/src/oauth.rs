// SPDX-License-Identifier: Apache-2.0

//! OAuth for public clients: the authorization code flow with PKCE in the
//! system browser, device authorization and token refresh. No flow uses a
//! client secret, because an app cannot keep one.
//!
//! - <https://www.rfc-editor.org/rfc/rfc8252> (native apps)
//! - <https://www.rfc-editor.org/rfc/rfc8628> (device authorization)

use std::{future::Future, time::Duration};

use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::{TcpListener, TcpStream},
    sync::mpsc,
    time::{sleep, timeout},
};
use url::Url;
use uuid::Uuid;

use crate::{
    error::{CommandError, ErrorCode},
    http::HttpClient,
    secret::Secret,
    service::{ServiceId, SignInMethod},
    vault::{now_ms, record::Credential},
};

/// The user must finish a browser sign-in in this time.
const BROWSER_SIGN_IN_TIME: Duration = Duration::from_secs(10 * 60);
const CALLBACK_READ_TIME: Duration = Duration::from_secs(5);
const MAX_CALLBACK_BYTES: usize = 8 * 1024;
/// Google accepts every port of the loopback address.
const ANY_PORT: &[u16] = &[0];
/// Cloudflare does not document a rule for loopback ports, so the OAuth client
/// must register the redirect URL of each of these ports.
const CLOUDFLARE_PORTS: &[u16] = &[28417, 28418, 28419];

/// What the app may do with a credential.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Access {
    Read,
    ReadWrite,
}

/// What a sign-in asks for.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Permissions {
    pub access: Access,
    /// The registration of notifications.
    pub notifications: bool,
}

impl Permissions {
    pub const READ: Self = Self {
        access: Access::Read,
        notifications: false,
    };
}

/// What uses the tokens of a sign-in.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Audience {
    Service(ServiceId),
    /// The application data folder of Google Drive.
    SettingsSync,
}

/// The narrowest scopes for the commands of an audience. `None` means that the
/// app has no command that needs the access.
fn scopes(audience: Audience, permissions: Permissions) -> Option<String> {
    match audience {
        Audience::Service(service_id) => service_scopes(service_id, permissions),
        // The scope gives access to the files that the app created in a hidden
        // folder, and to nothing else.
        Audience::SettingsSync => (permissions == Permissions::READ)
            .then(|| "https://www.googleapis.com/auth/drive.appdata".to_owned()),
    }
}

fn service_scopes(service_id: ServiceId, permissions: Permissions) -> Option<String> {
    let access = access_scopes(service_id, permissions.access)?;
    match (service_id, permissions.notifications) {
        (_, false) => Some(access.to_owned()),
        // The deletion of a service hook needs `project:admin`, which can also
        // delete projects. The app does not ask for it, so the user deletes the
        // hook in Sentry.
        (ServiceId::Sentry, true) => Some(format!("{access} project:read project:write")),
        // Cloudflare lists its scopes only for accounts, and its documentation
        // does not name the one for `Notifications Write`. A connection with a
        // token has the registration.
        _ => None,
    }
}

fn access_scopes(service_id: ServiceId, access: Access) -> Option<&'static str> {
    match (service_id, access) {
        (ServiceId::Sentry, Access::Read) => Some("org:read event:read"),
        (ServiceId::Sentry, Access::ReadWrite) => Some("org:read event:read event:write"),
        // Without `account-settings.read`, the list of accounts can be empty.
        // `page.read` is in place of the narrower `pages.metadata_read`, which
        // Cloudflare reportedly refuses for the clients of third parties.
        // `offline_access` gives a refresh token.
        (ServiceId::Cloudflare, Access::Read) => Some(
            "account-settings.read zone.read dns.read page.read workers-scripts.metadata_read \
             offline_access",
        ),
        (ServiceId::Cloudflare, Access::ReadWrite) => Some(
            "account-settings.read zone.read dns.read dns.write cache.purge page.read \
             workers-scripts.metadata_read offline_access",
        ),
        (ServiceId::SearchConsole, Access::Read) => {
            Some("https://www.googleapis.com/auth/webmasters.readonly")
        }
        (ServiceId::Firebase, Access::Read) => {
            Some("https://www.googleapis.com/auth/firebase.readonly")
        }
        _ => None,
    }
}

/// Addresses of one authorization server.
#[derive(Debug, Clone)]
struct Server {
    /// The authorization page, or the endpoint that starts a device
    /// authorization.
    start: Url,
    token: Url,
    allow_http: bool,
}

impl Server {
    fn https(start: &str, token: &str) -> Self {
        let parse = |url| Url::parse(url).expect("a built-in OAuth address is a valid URL");
        Self {
            start: parse(start),
            token: parse(token),
            allow_http: false,
        }
    }
}

/// The OAuth client for one audience.
#[derive(Debug, Clone)]
pub struct Provider {
    audience: Audience,
    client_id: String,
    server: Server,
    ports: &'static [u16],
}

#[derive(Debug, Clone)]
struct Client {
    /// `None` when the build has no client ID.
    id: Option<String>,
    server: Server,
}

/// The OAuth clients of this build.
#[derive(Debug, Clone)]
pub struct OAuthConfig {
    sentry: Client,
    cloudflare: Client,
    google: Client,
    /// Whether the browser can return to the app through the loopback address.
    /// Google and the platforms do not support that on Android and iOS.
    loopback: bool,
}

impl OAuthConfig {
    /// Reads the client IDs that the build received. A client ID is public.
    pub fn from_build() -> Self {
        let id = |value: Option<&str>| value.filter(|id| !id.is_empty()).map(str::to_owned);
        Self {
            sentry: Client {
                id: id(option_env!("DELIDEV_SENTRY_OAUTH_CLIENT_ID")),
                server: Server::https(
                    "https://sentry.io/oauth/device/code/",
                    "https://sentry.io/oauth/token/",
                ),
            },
            cloudflare: Client {
                id: id(option_env!("DELIDEV_CLOUDFLARE_OAUTH_CLIENT_ID")),
                server: Server::https(
                    "https://dash.cloudflare.com/oauth2/auth",
                    "https://dash.cloudflare.com/oauth2/token",
                ),
            },
            google: Client {
                id: id(option_env!("DELIDEV_GOOGLE_OAUTH_CLIENT_ID")),
                server: Server::https(
                    "https://accounts.google.com/o/oauth2/v2/auth",
                    "https://oauth2.googleapis.com/token",
                ),
            },
            loopback: cfg!(not(any(target_os = "android", target_os = "ios"))),
        }
    }

    pub fn provider(&self, service_id: ServiceId) -> Option<Provider> {
        let (client, ports) = match service_id {
            ServiceId::Sentry => (&self.sentry, ANY_PORT),
            ServiceId::Cloudflare => (&self.cloudflare, CLOUDFLARE_PORTS),
            ServiceId::SearchConsole | ServiceId::Firebase => (&self.google, ANY_PORT),
            _ => return None,
        };
        Some(Provider {
            audience: Audience::Service(service_id),
            client_id: client.id.clone()?,
            server: client.server.clone(),
            ports,
        })
    }

    /// The Google client with the access to the copy of the vault.
    pub fn settings_sync(&self) -> Option<Provider> {
        Some(Provider {
            audience: Audience::SettingsSync,
            client_id: self.google.id.clone()?,
            server: self.google.server.clone(),
            ports: ANY_PORT,
        })
    }

    /// Whether this build can start a sign-in for settings sync.
    pub fn supports_settings_sync(&self) -> bool {
        self.loopback && self.settings_sync().is_some()
    }

    /// Whether this build can start a sign-in with `method`.
    pub fn supports(&self, service_id: ServiceId, method: SignInMethod) -> bool {
        match method {
            SignInMethod::Token => service_id.accepts_token(),
            SignInMethod::Browser => {
                self.loopback
                    && service_id != ServiceId::Sentry
                    && self.provider(service_id).is_some()
            }
            SignInMethod::DeviceAuthorization => {
                service_id == ServiceId::Sentry && self.provider(service_id).is_some()
            }
        }
    }
}

/// Tokens of a successful response.
#[derive(Debug, Deserialize)]
struct TokenResponse {
    access_token: Secret,
    refresh_token: Option<Secret>,
    /// Seconds.
    expires_in: Option<u64>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Refusal {
    Pending,
    SlowDown,
    Denied,
    Expired,
    Other,
}

#[derive(Deserialize)]
struct ErrorResponse {
    error: String,
}

impl Refusal {
    fn parse(error: &str) -> Self {
        match error {
            "authorization_pending" => Self::Pending,
            "slow_down" => Self::SlowDown,
            "access_denied" => Self::Denied,
            "expired_token" => Self::Expired,
            _ => Self::Other,
        }
    }
}

impl From<Refusal> for CommandError {
    fn from(refusal: Refusal) -> Self {
        match refusal {
            Refusal::Denied => ErrorCode::SignInDenied,
            Refusal::Expired => ErrorCode::SignInExpired,
            _ => ErrorCode::SignInFailed,
        }
        .into()
    }
}

/// A random value with 256 bits, as Base64 for a URL.
fn random_value() -> Result<String, CommandError> {
    let mut bytes = [0; 32];
    getrandom::fill(&mut bytes).map_err(|_| ErrorCode::Internal)?;
    Ok(URL_SAFE_NO_PAD.encode(bytes))
}

impl Provider {
    pub fn method(&self) -> SignInMethod {
        if self.audience == Audience::Service(ServiceId::Sentry) {
            SignInMethod::DeviceAuthorization
        } else {
            SignInMethod::Browser
        }
    }

    pub fn has_access(&self, permissions: Permissions) -> bool {
        scopes(self.audience, permissions).is_some()
    }

    async fn request_token(
        &self,
        http: &HttpClient,
        fields: &[(&str, &str)],
    ) -> Result<Result<TokenResponse, Refusal>, CommandError> {
        let mut form = vec![("client_id", self.client_id.as_str())];
        form.extend_from_slice(fields);
        let response = http
            .post_form(self.server.token.clone(), self.server.allow_http, &form)
            .await?;
        if !response.success {
            let error: ErrorResponse = response.json()?;
            return Ok(Err(Refusal::parse(&error.error)));
        }
        let tokens: TokenResponse = response.json()?;
        let usable = |token: &Secret| {
            !token.expose().is_empty() && token.expose().bytes().all(|byte| byte.is_ascii_graphic())
        };
        if !usable(&tokens.access_token) {
            return Err(ErrorCode::UnreadableResponse.into());
        }
        Ok(Ok(tokens))
    }

    /// Gets a new access token. `None` means that the service rejected the
    /// refresh token.
    pub async fn refresh(
        &self,
        http: &HttpClient,
        grant: &Grant,
    ) -> Result<Option<Grant>, CommandError> {
        let Some(refresh_token) = &grant.refresh_token else {
            return Ok(None);
        };
        let fields = [
            ("grant_type", "refresh_token"),
            ("refresh_token", refresh_token.expose()),
        ];
        let Ok(tokens) = self.request_token(http, &fields).await? else {
            return Ok(None);
        };
        Ok(Some(Grant {
            // A service that does not rotate the refresh token omits it.
            refresh_token: tokens.refresh_token.or_else(|| grant.refresh_token.clone()),
            access_token: tokens.access_token,
            expires_at_ms: expires_at_ms(tokens.expires_in),
            ..grant.clone()
        }))
    }

    /// Prepares a sign-in and returns what the user needs to finish it.
    pub async fn start(
        &self,
        http: &HttpClient,
        permissions: Permissions,
    ) -> Result<Flow, CommandError> {
        let scope = scopes(self.audience, permissions).ok_or(ErrorCode::SignInUnavailable)?;

        match self.method() {
            SignInMethod::DeviceAuthorization => self.start_device(http, &scope, permissions).await,
            _ => self.start_browser(&scope, permissions).await,
        }
    }

    async fn start_browser(
        &self,
        scope: &str,
        permissions: Permissions,
    ) -> Result<Flow, CommandError> {
        let listener = bind_loopback(self.ports).await?;
        let port = listener
            .local_addr()
            .map_err(|_| ErrorCode::SignInFailed)?
            .port();
        let redirect_uri = format!("http://127.0.0.1:{port}");
        let verifier = Secret::new(random_value()?);
        let state = Secret::new(random_value()?);
        let challenge = URL_SAFE_NO_PAD.encode(Sha256::digest(verifier.expose()));

        let mut page = self.server.start.clone();
        page.query_pairs_mut()
            .append_pair("response_type", "code")
            .append_pair("client_id", &self.client_id)
            .append_pair("redirect_uri", &redirect_uri)
            .append_pair("scope", scope)
            .append_pair("state", state.expose())
            .append_pair("code_challenge", &challenge)
            .append_pair("code_challenge_method", "S256");

        Ok(Flow {
            provider: self.clone(),
            permissions,
            page,
            user_code: None,
            expires_at_ms: now_ms() + BROWSER_SIGN_IN_TIME.as_millis() as u64,
            kind: FlowKind::Browser {
                listener,
                redirect_uri,
                verifier,
                state,
            },
        })
    }

    async fn start_device(
        &self,
        http: &HttpClient,
        scope: &str,
        permissions: Permissions,
    ) -> Result<Flow, CommandError> {
        #[derive(Deserialize)]
        struct DeviceResponse {
            device_code: Secret,
            user_code: String,
            verification_uri: Url,
            verification_uri_complete: Option<Url>,
            expires_in: u64,
            interval: Option<u64>,
        }

        let response = http
            .post_form(
                self.server.start.clone(),
                self.server.allow_http,
                &[("client_id", &self.client_id), ("scope", scope)],
            )
            .await?;
        if !response.success {
            return Err(ErrorCode::SignInFailed.into());
        }
        let device: DeviceResponse = response.json()?;
        let page = device
            .verification_uri_complete
            .unwrap_or(device.verification_uri);
        // The app opens this page, so it must belong to the service.
        if page.origin() != self.server.start.origin() {
            return Err(ErrorCode::UnreadableResponse.into());
        }

        Ok(Flow {
            provider: self.clone(),
            permissions,
            page,
            user_code: Some(device.user_code),
            expires_at_ms: now_ms().saturating_add(device.expires_in.saturating_mul(1000)),
            kind: FlowKind::Device {
                device_code: device.device_code,
                // RFC 8628 defines the default. The lower limit protects the
                // service from a busy loop.
                interval: Duration::from_secs(device.interval.unwrap_or(5).max(1)),
            },
        })
    }
}

fn expires_at_ms(expires_in: Option<u64>) -> Option<u64> {
    expires_in.map(|seconds| now_ms().saturating_add(seconds.saturating_mul(1000)))
}

/// The tokens of one sign-in.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Grant {
    /// Identifies the sign-in. A refresh keeps it.
    pub id: Uuid,
    pub access: Access,
    /// The sign-in can register notifications.
    #[serde(default)]
    pub notifications: bool,
    pub access_token: Secret,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub refresh_token: Option<Secret>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub expires_at_ms: Option<u64>,
}

impl Grant {
    /// Whether the access token is valid for at least one more minute, so that
    /// it does not expire during a request.
    pub fn is_fresh(&self, now_ms: u64) -> bool {
        self.expires_at_ms
            .is_none_or(|expires_at_ms| expires_at_ms > now_ms.saturating_add(60_000))
    }
}

/// A started sign-in.
pub struct Flow {
    provider: Provider,
    permissions: Permissions,
    /// The page that the user opens.
    pub page: Url,
    pub user_code: Option<String>,
    pub expires_at_ms: u64,
    kind: FlowKind,
}

enum FlowKind {
    Browser {
        listener: TcpListener,
        redirect_uri: String,
        verifier: Secret,
        state: Secret,
    },
    Device {
        device_code: Secret,
        interval: Duration,
    },
}

impl Flow {
    /// Waits until the user finishes the sign-in in the browser.
    /// `completed_text` is the translated text that the browser then shows.
    pub async fn finish(
        self,
        http: &HttpClient,
        completed_text: &str,
    ) -> Result<Credential, CommandError> {
        let remaining = Duration::from_millis(self.expires_at_ms.saturating_sub(now_ms()));
        let Permissions {
            access,
            notifications,
        } = self.permissions;
        let tokens = timeout(remaining, self.tokens(http, completed_text))
            .await
            .map_err(|_| ErrorCode::SignInExpired)??;

        Ok(Credential::OAuth(Grant {
            id: Uuid::now_v7(),
            access,
            notifications,
            access_token: tokens.access_token,
            refresh_token: tokens.refresh_token,
            expires_at_ms: expires_at_ms(tokens.expires_in),
        }))
    }

    async fn tokens(
        self,
        http: &HttpClient,
        completed_text: &str,
    ) -> Result<TokenResponse, CommandError> {
        match self.kind {
            FlowKind::Browser {
                listener,
                redirect_uri,
                verifier,
                state,
            } => {
                let code = receive_code(listener, state, completed_text.to_owned()).await?;
                let fields = [
                    ("grant_type", "authorization_code"),
                    ("code", code.expose()),
                    ("redirect_uri", &redirect_uri),
                    ("code_verifier", verifier.expose()),
                ];
                Ok(self.provider.request_token(http, &fields).await??)
            }
            FlowKind::Device {
                device_code,
                interval,
            } => {
                let fields = [
                    ("grant_type", "urn:ietf:params:oauth:grant-type:device_code"),
                    ("device_code", device_code.expose()),
                ];
                poll(interval, || self.provider.request_token(http, &fields)).await
            }
        }
    }
}

/// Asks for the tokens until the user decides. A temporary failure does not end
/// the sign-in.
async fn poll<F>(
    mut interval: Duration,
    mut request: impl FnMut() -> F,
) -> Result<TokenResponse, CommandError>
where
    F: Future<Output = Result<Result<TokenResponse, Refusal>, CommandError>>,
{
    loop {
        sleep(interval).await;
        match request().await {
            Ok(Ok(tokens)) => return Ok(tokens),
            Ok(Err(Refusal::Pending)) => {}
            Ok(Err(Refusal::SlowDown)) => interval += Duration::from_secs(5),
            Ok(Err(refusal)) => return Err(refusal.into()),
            Err(error) => match error.code {
                ErrorCode::Unreachable | ErrorCode::TimedOut | ErrorCode::ServiceFailed => {}
                ErrorCode::RateLimited => interval += Duration::from_secs(5),
                _ => return Err(error),
            },
        }
    }
}

async fn bind_loopback(ports: &[u16]) -> Result<TcpListener, CommandError> {
    for &port in ports {
        if let Ok(listener) = TcpListener::bind(("127.0.0.1", port)).await {
            return Ok(listener);
        }
    }
    Err(ErrorCode::SignInFailed.into())
}

/// Accepts connections until one of them carries the answer. Browsers also open
/// connections without a request, so each one has its own task.
async fn receive_code(
    listener: TcpListener,
    state: Secret,
    completed_text: String,
) -> Result<Secret, CommandError> {
    let (sender, mut answers) = mpsc::channel(1);
    loop {
        tokio::select! {
            accepted = listener.accept() => {
                let Ok((stream, _)) = accepted else { continue };
                let (sender, state, text) =
                    (sender.clone(), state.clone(), completed_text.clone());
                tokio::spawn(async move {
                    if let Ok(Some(answer)) =
                        timeout(CALLBACK_READ_TIME, answer(stream, &state, &text)).await
                    {
                        let _ = sender.send(answer).await;
                    }
                });
            }
            Some(answer) = answers.recv() => return Ok(answer?),
        }
    }
}

/// Handles one request to the loopback address. A request without the secret
/// `state` of this sign-in changes nothing.
async fn answer(
    mut stream: TcpStream,
    state: &Secret,
    completed_text: &str,
) -> Option<Result<Secret, Refusal>> {
    let mut request = Vec::new();
    while !request.windows(4).any(|end| end == b"\r\n\r\n") {
        let mut chunk = [0; 1024];
        let length = stream.read(&mut chunk).await.ok()?;
        if length == 0 || request.len() + length > MAX_CALLBACK_BYTES {
            return None;
        }
        request.extend_from_slice(&chunk[..length]);
    }
    let answer = std::str::from_utf8(&request)
        .ok()
        .and_then(|request| request.strip_prefix("GET "))
        .and_then(|request| request.split_once(' '))
        .and_then(|(target, _)| parse_callback(target, state));

    let (status, text) = match &answer {
        Some(_) => ("200 OK", completed_text),
        None => ("404 Not Found", ""),
    };
    // Plain text, so the browser never reads the text as HTML.
    let response = format!(
        "HTTP/1.1 {status}\r\nContent-Type: text/plain; charset=utf-8\r\nX-Content-Type-Options: \
         nosniff\r\nCache-Control: no-store\r\nConnection: close\r\nContent-Length: \
         {}\r\n\r\n{text}",
        text.len()
    );
    let _ = stream.write_all(response.as_bytes()).await;
    let _ = stream.shutdown().await;
    answer
}

fn parse_callback(target: &str, state: &Secret) -> Option<Result<Secret, Refusal>> {
    let url = Url::parse("http://127.0.0.1").ok()?.join(target).ok()?;
    let field = |name: &str| {
        url.query_pairs()
            .find(|(key, _)| key == name)
            .map(|(_, value)| value.into_owned())
    };
    if field("state")? != state.expose() {
        return None;
    }
    Some(match (field("code"), field("error")) {
        (Some(code), None) => Ok(Secret::new(code)),
        (_, Some(error)) => Err(Refusal::parse(&error)),
        (None, None) => Err(Refusal::Other),
    })
}

#[cfg(test)]
pub mod testing {
    use super::*;

    impl OAuthConfig {
        /// Uses `url` for every authorization server.
        pub fn fixture(url: &Url) -> Self {
            let client = || Client {
                id: Some("client".to_owned()),
                server: Server {
                    start: url.join("start").unwrap(),
                    token: url.join("token").unwrap(),
                    allow_http: true,
                },
            };
            Self {
                sentry: client(),
                cloudflare: client(),
                google: client(),
                loopback: true,
            }
        }

        pub fn without_clients() -> Self {
            let mut config = Self::fixture(&Url::parse("http://127.0.0.1/").unwrap());
            for client in [
                &mut config.sentry,
                &mut config.cloudflare,
                &mut config.google,
            ] {
                client.id = None;
            }
            config
        }

        pub fn without_loopback(mut self) -> Self {
            self.loopback = false;
            self
        }
    }

    /// Plays the browser: requests the redirect URL of a sign-in page with the
    /// given query and returns the response.
    pub fn visit_redirect(page: &Url, query: &str) -> String {
        use std::io::{Read, Write};

        let field = |name: &str| {
            page.query_pairs()
                .find(|(key, _)| key == name)
                .unwrap()
                .1
                .into_owned()
        };
        let redirect = Url::parse(&field("redirect_uri")).unwrap();
        let query = query.replace("STATE", &field("state"));
        let address = ("127.0.0.1", redirect.port().unwrap());
        let mut stream = std::net::TcpStream::connect(address).unwrap();
        write!(stream, "GET /?{query} HTTP/1.1\r\nHost: localhost\r\n\r\n").unwrap();
        let mut response = String::new();
        stream.read_to_string(&mut response).unwrap();
        response
    }
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};

    use super::{testing::visit_redirect, *};
    use crate::http::{
        Limits,
        testing::{Fixture, ok, respond},
    };

    fn http() -> HttpClient {
        HttpClient::new(Limits::default()).unwrap()
    }

    const READ: Permissions = Permissions {
        access: Access::Read,
        notifications: false,
    };
    const READ_WRITE: Permissions = Permissions {
        access: Access::ReadWrite,
        notifications: false,
    };

    fn provider(service_id: ServiceId, fixture: &Fixture) -> Provider {
        OAuthConfig::fixture(&fixture.url)
            .provider(service_id)
            .unwrap()
    }

    fn form(body: &str) -> Vec<(String, String)> {
        url::form_urlencoded::parse(body.as_bytes())
            .into_owned()
            .collect()
    }

    fn block_on<F: Future>(future: F) -> F::Output {
        tauri::async_runtime::block_on(future)
    }

    /// Runs a browser sign-in in which the browser sends `queries`.
    fn browser(
        fixture: &Fixture,
        queries: &[&str],
    ) -> (Url, Result<Credential, CommandError>, Vec<String>) {
        let http = http();
        let flow = block_on(provider(ServiceId::Firebase, fixture).start(&http, READ)).unwrap();
        let page = flow.page.clone();
        let queries: Vec<_> = queries.iter().map(|query| (*query).to_owned()).collect();
        let visited = page.clone();
        let user = std::thread::spawn(move || {
            queries
                .iter()
                .map(|query| visit_redirect(&visited, query))
                .collect()
        });
        let result = block_on(flow.finish(&http, "Done <b>"));
        (page, result, user.join().unwrap())
    }

    #[test]
    fn browser_sign_in_uses_pkce_and_no_secret() {
        let fixture = Fixture::new(vec![ok(json!({
            "access_token": "access",
            "refresh_token": "refresh",
            "expires_in": 3600,
            "token_type": "Bearer",
        }))]);

        // A request with a wrong state must not end the sign-in.
        let (page, result, responses) = browser(
            &fixture,
            &["code=evil&state=wrong", "code=good&state=STATE"],
        );

        assert!(responses[0].starts_with("HTTP/1.1 404"));
        assert!(responses[1].contains("text/plain"));
        assert!(responses[1].ends_with("Done <b>"));
        let Ok(Credential::OAuth(grant)) = result else {
            panic!("the sign-in failed");
        };
        assert_eq!(grant.access_token.expose(), "access");
        assert!(grant.is_fresh(now_ms()));
        assert!(!grant.is_fresh(now_ms() + 3_600_000));

        let page: Vec<_> = page.query_pairs().into_owned().collect();
        let field = |name: &str| {
            let (_, value) = page.iter().find(|(key, _)| key == name).unwrap();
            value.as_str()
        };
        assert_eq!(field("code_challenge_method"), "S256");
        assert_eq!(
            field("scope"),
            "https://www.googleapis.com/auth/firebase.readonly"
        );
        let request = form(&fixture.received()[0].body);
        let names: Vec<_> = request.iter().map(|(name, _)| name.as_str()).collect();
        assert_eq!(
            names,
            [
                "client_id",
                "grant_type",
                "code",
                "redirect_uri",
                "code_verifier"
            ]
        );
        assert_eq!(request[2].1, "good");
        assert_eq!(request[3].1, field("redirect_uri"));
        assert_eq!(
            URL_SAFE_NO_PAD.encode(Sha256::digest(&request[4].1)),
            field("code_challenge")
        );
    }

    #[test]
    fn cloudflare_sign_in_requests_the_scopes_of_its_commands() {
        let fixture = Fixture::new(vec![]);
        for (access, expected) in [
            (
                READ,
                "account-settings.read zone.read dns.read page.read workers-scripts.metadata_read \
                 offline_access",
            ),
            (
                READ_WRITE,
                "account-settings.read zone.read dns.read dns.write cache.purge page.read \
                 workers-scripts.metadata_read offline_access",
            ),
        ] {
            let provider = Provider {
                // Other tests can use the registered ports at the same time.
                ports: ANY_PORT,
                ..provider(ServiceId::Cloudflare, &fixture)
            };

            let flow = block_on(provider.start(&http(), access)).unwrap();

            let (_, scope) = flow
                .page
                .query_pairs()
                .find(|(name, _)| name == "scope")
                .unwrap();
            assert_eq!(scope, expected);
        }
    }

    #[test]
    fn browser_sign_in_reports_a_refusal() {
        let fixture = Fixture::new(vec![respond(400, &[], r#"{"error":"invalid_grant"}"#)]);

        let (_, denied, _) = browser(&fixture, &["error=access_denied&state=STATE"]);
        let (_, failed, _) = browser(&fixture, &["code=old&state=STATE"]);

        assert_eq!(denied, Err(ErrorCode::SignInDenied.into()));
        assert_eq!(failed, Err(ErrorCode::SignInFailed.into()));
    }

    fn device_response(page: &str) -> Value {
        json!({
            "device_code": "device",
            "user_code": "ABCD-EFGH",
            "verification_uri": page,
            "expires_in": 600,
            "interval": 1,
        })
    }

    #[test]
    fn device_sign_in_waits_for_the_user() {
        // The page must have the origin of the fixture, which exists only after
        // the fixture starts.
        let pending = respond(400, &[], r#"{"error":"authorization_pending"}"#);
        let fixture = Fixture::with_url(|url| {
            vec![
                ok(device_response(&format!("{url}oauth/device/"))),
                pending,
                ok(json!({ "access_token": "access" })),
            ]
        });
        let http = http();

        let flow =
            block_on(provider(ServiceId::Sentry, &fixture).start(&http, READ_WRITE)).unwrap();
        assert_eq!(flow.user_code.as_deref(), Some("ABCD-EFGH"));
        let credential = block_on(flow.finish(&http, "")).unwrap();

        let Credential::OAuth(grant) = credential else {
            panic!("not an OAuth credential");
        };
        assert_eq!(grant.expires_at_ms, None);
        assert!(grant.is_fresh(u64::MAX));
        assert_eq!(
            fixture.received()[0].body,
            "client_id=client&scope=org%3Aread+event%3Aread+event%3Awrite"
        );
        assert_eq!(fixture.lines().len(), 3);
    }

    #[test]
    fn device_sign_in_opens_no_foreign_page() {
        let fixture = Fixture::new(vec![ok(device_response("https://evil.test/"))]);

        let result = block_on(provider(ServiceId::Sentry, &fixture).start(&http(), READ));

        assert_eq!(
            result.err().map(|error| error.code),
            Some(ErrorCode::UnreadableResponse)
        );
    }

    #[test]
    fn a_refresh_keeps_the_sign_in_and_rotates_the_token() {
        let fixture = Fixture::new(vec![
            ok(json!({ "access_token": "a2", "refresh_token": "r2", "expires_in": 60 })),
            ok(json!({ "access_token": "a3" })),
            respond(401, &[], r#"{"error":"invalid_client"}"#),
        ]);
        let provider = provider(ServiceId::Sentry, &fixture);
        let http = http();
        let grant = Grant {
            id: Uuid::now_v7(),
            access: Access::Read,
            notifications: false,
            access_token: Secret::new("a1"),
            refresh_token: Some(Secret::new("r1")),
            expires_at_ms: Some(1),
        };

        let second = block_on(provider.refresh(&http, &grant)).unwrap().unwrap();
        let third = block_on(provider.refresh(&http, &second)).unwrap().unwrap();
        let rejected = block_on(provider.refresh(&http, &third)).unwrap();

        assert_eq!((second.id, third.id), (grant.id, grant.id));
        assert_eq!(second.refresh_token, Some(Secret::new("r2")));
        // The response has no new refresh token, so the old one stays.
        assert_eq!(third.refresh_token, Some(Secret::new("r2")));
        assert_eq!(rejected, None);
        assert_eq!(
            fixture.received()[1].body,
            "client_id=client&grant_type=refresh_token&refresh_token=r2"
        );
    }

    #[test]
    fn a_build_without_clients_supports_only_tokens() {
        let config = OAuthConfig::without_clients();

        for service in ServiceId::ALL {
            assert!(!config.supports(service, SignInMethod::Browser));
            assert!(!config.supports(service, SignInMethod::DeviceAuthorization));
        }
        assert!(config.supports(ServiceId::Sentry, SignInMethod::Token));
        assert!(!config.supports(ServiceId::Firebase, SignInMethod::Token));
    }

    #[test]
    fn a_platform_without_loopback_supports_only_device_authorization() {
        let config =
            OAuthConfig::fixture(&Url::parse("http://127.0.0.1/").unwrap()).without_loopback();

        assert!(config.supports(ServiceId::Sentry, SignInMethod::DeviceAuthorization));
        assert!(!config.supports(ServiceId::Cloudflare, SignInMethod::Browser));
        assert!(!config.supports(ServiceId::Firebase, SignInMethod::Browser));
    }

    #[test]
    fn google_services_have_no_write_access() {
        assert!(service_scopes(ServiceId::Firebase, READ_WRITE).is_none());
        assert!(service_scopes(ServiceId::SearchConsole, READ_WRITE).is_none());
        assert!(service_scopes(ServiceId::Cloudflare, READ_WRITE).is_some());
    }

    #[test]
    fn only_sentry_asks_for_the_registration_of_notifications() {
        let notifications = |permissions| Permissions {
            notifications: true,
            ..permissions
        };

        assert_eq!(
            service_scopes(ServiceId::Sentry, notifications(READ)).as_deref(),
            Some("org:read event:read project:read project:write")
        );
        for service_id in [ServiceId::Cloudflare, ServiceId::Firebase] {
            assert!(service_scopes(service_id, notifications(READ)).is_none());
        }
    }
}
