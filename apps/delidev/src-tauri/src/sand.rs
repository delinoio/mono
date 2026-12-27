// SPDX-License-Identifier: Apache-2.0
//! The native transport holds Logto credentials in memory. The bundled UI
//! supplies a Connect procedure and its JSON message, never an API origin.

use std::{
    collections::HashMap,
    time::{Duration, Instant},
};

use reqwest::Method;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use tauri::{AppHandle, State};
use tauri_plugin_opener::OpenerExt;
use tokio::sync::Mutex;
use url::Url;
use uuid::Uuid;

use crate::{
    error::{CommandError, ErrorCode, Field},
    http::{Body, HttpClient, Request},
    secret::Secret,
};

type Result<T> = std::result::Result<T, CommandError>;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Product {
    SandCrew,
    SandRun,
    OwnSand,
}

impl Product {
    fn api(self) -> &'static str {
        match self {
            Self::SandCrew => "https://sandcrew.api.delino.io",
            Self::SandRun => "https://sandrun.api.delino.io",
            Self::OwnSand => "https://ownsand.api.delino.io",
        }
    }

    fn console(self, organization_id: Option<Uuid>) -> String {
        let product = match self {
            Self::SandCrew => "sandcrew",
            Self::SandRun => "sandrun",
            Self::OwnSand => "ownsand",
        };
        match organization_id {
            Some(id) => format!("https://console.delino.io/orgs/{id}/{product}"),
            None => format!("https://console.delino.io/products/{product}"),
        }
    }

    fn procedure(path: &str) -> Result<Self> {
        match path {
            "/delino.sandcrew.v1.OrganizationService/ListOrganizations"
            | "/delino.sandcrew.v1.OrganizationService/ListRunnerProfiles"
            | "/delino.sandcrew.v1.SessionService/ListSessions"
            | "/delino.sandcrew.v1.SessionService/GetSession"
            | "/delino.sandcrew.v1.SessionService/CreateSession"
            | "/delino.sandcrew.v1.SessionService/ListSessionEvents"
            | "/delino.sandcrew.v1.SessionService/SendMessage"
            | "/delino.sandcrew.v1.SessionService/AnswerPermission"
            | "/delino.sandcrew.v1.SessionService/CancelTurn" => Ok(Self::SandCrew),
            "/delino.sandrun.v1.OrganizationService/ListOrganizations"
            | "/delino.sandrun.v1.WorkService/ListRequests"
            | "/delino.sandrun.v1.WorkService/CancelRequest" => Ok(Self::SandRun),
            "/delino.ownsand.v1.OrganizationService/ListOrganizations"
            | "/delino.ownsand.v1.DeviceService/ListDevices"
            | "/delino.ownsand.v1.SandboxService/ListSandboxes"
            | "/delino.ownsand.v1.SandboxService/PauseSandbox"
            | "/delino.ownsand.v1.SandboxService/ResumeSandbox" => Ok(Self::OwnSand),
            _ => Err(CommandError::invalid(Field::Resource)),
        }
    }
}

struct Config {
    tenant: Url,
    app_id: String,
}
impl Config {
    fn from_build() -> Option<Self> {
        // The mobile CLI wrapper forwards the pair under Tauri's prefix.
        // Use the original names for desktop and direct Cargo builds.
        if cfg!(mobile)
            && let (Some(endpoint), Some(app_id)) = (
                option_env!("TAURI_DELIDEV_LOGTO_ENDPOINT"),
                option_env!("TAURI_DELIDEV_LOGTO_APP_ID"),
            )
        {
            return Self::new(endpoint, app_id);
        }
        Self::new(
            option_env!("DELIDEV_LOGTO_ENDPOINT")?,
            option_env!("DELIDEV_LOGTO_APP_ID")?,
        )
    }

    fn new(endpoint: &str, app_id: &str) -> Option<Self> {
        let tenant = Url::parse(endpoint).ok()?;
        (tenant.scheme() == "https"
            && tenant.host().is_some()
            && tenant.username().is_empty()
            && tenant.password().is_none()
            && tenant.query().is_none()
            && tenant.fragment().is_none()
            && tenant.path() == "/"
            && !app_id.trim().is_empty())
        .then(|| Self {
            tenant,
            app_id: app_id.into(),
        })
    }

    fn verify(&self, url: &Url) -> bool {
        url.origin() == self.tenant.origin()
            && url.username().is_empty()
            && url.password().is_none()
    }
}

#[derive(Deserialize)]
struct Device {
    device_code: Secret,
    user_code: String,
    verification_uri: Url,
    verification_uri_complete: Option<Url>,
    expires_in: u64,
    interval: Option<u64>,
}

#[derive(Deserialize)]
struct Grant {
    refresh_token: Secret,
}
#[derive(Deserialize)]
struct Token {
    access_token: Secret,
    refresh_token: Option<Secret>,
    expires_in: u64,
}
#[derive(Deserialize)]
struct Rejection {
    error: String,
}

struct Session {
    id: Uuid,
    refresh: Secret,
    access: HashMap<Product, (Instant, Secret)>,
}

pub struct Sand {
    config: Option<Config>,
    http: Result<HttpClient>,
    session: Mutex<Option<Session>>,
    attempt: Mutex<Option<Uuid>>,
}

impl Sand {
    pub fn new(http: Result<HttpClient>) -> Self {
        Self {
            config: Config::from_build(),
            http,
            session: Mutex::default(),
            attempt: Mutex::default(),
        }
    }

    fn http(&self) -> Result<&HttpClient> {
        self.http.as_ref().map_err(|e| *e)
    }

    fn config(&self) -> Result<&Config> {
        self.config
            .as_ref()
            .ok_or(ErrorCode::SignInUnavailable.into())
    }

    async fn form(&self, path: &str, fields: &[(&str, &str)]) -> Result<crate::http::FormResponse> {
        let config = self.config()?;
        let url = config
            .tenant
            .join(path)
            .map_err(|_| ErrorCode::SignInUnavailable)?;
        self.http()?.post_form(url, cfg!(test), fields).await
    }

    async fn device(&self) -> Result<Device> {
        let config = self.config()?;
        let response = self
            .form(
                "oidc/device/auth",
                &[
                    ("client_id", &config.app_id),
                    (
                        "scope",
                        "openid offline_access sandcrew:use sandrun:use ownsand:use",
                    ),
                    ("resource", Product::SandCrew.api()),
                    ("resource", Product::SandRun.api()),
                    ("resource", Product::OwnSand.api()),
                ],
            )
            .await?;
        if !response.success {
            return Err(ErrorCode::SignInFailed.into());
        }
        let device: Device = response.json()?;
        if device.device_code.expose().is_empty()
            || device.user_code.is_empty()
            || !config.verify(&device.verification_uri)
            || device
                .verification_uri_complete
                .as_ref()
                .is_some_and(|url| !config.verify(url))
            || device.expires_in == 0
        {
            return Err(ErrorCode::SignInFailed.into());
        }
        Ok(device)
    }

    async fn poll(&self, id: Uuid, device: Device) -> Result<Uuid> {
        let mut interval = device.interval.filter(|i| *i > 0).unwrap_or(5);
        let deadline = Instant::now() + Duration::from_secs(device.expires_in.min(3600));
        loop {
            let delay = Duration::from_secs(interval);
            if delay >= deadline.saturating_duration_since(Instant::now()) {
                return Err(ErrorCode::SignInExpired.into());
            }
            tokio::time::sleep(delay).await;
            if *self.attempt.lock().await != Some(id) {
                return Err(ErrorCode::SignInCanceled.into());
            }
            if Instant::now() >= deadline {
                return Err(ErrorCode::SignInExpired.into());
            }
            let response = self
                .form(
                    "oidc/token",
                    &[
                        ("client_id", &self.config()?.app_id),
                        ("grant_type", "urn:ietf:params:oauth:grant-type:device_code"),
                        ("device_code", device.device_code.expose()),
                    ],
                )
                .await;
            let response = match response {
                // The OS can close the app's connections while the user signs
                // in through the browser. Keep the same grant and poll
                // interval.
                Err(e) if e.code == ErrorCode::Unreachable => {
                    tracing::warn!(?e.code, "retrying interrupted device authorization poll");
                    continue;
                }
                Err(e) if e.code == ErrorCode::TimedOut => {
                    interval = interval.saturating_mul(2);
                    continue;
                }
                other => other?,
            };
            if response.success {
                let grant: Grant = response.json()?;
                if grant.refresh_token.expose().is_empty() {
                    return Err(ErrorCode::SignInFailed.into());
                }
                let mut current = self.attempt.lock().await;
                if *current != Some(id) {
                    return Err(ErrorCode::SignInCanceled.into());
                }
                *current = None;
                *self.session.lock().await = Some(Session {
                    id,
                    refresh: grant.refresh_token,
                    access: HashMap::new(),
                });
                return Ok(id);
            }
            match response.json::<Rejection>()?.error.as_str() {
                "authorization_pending" => {}
                "slow_down" => interval = interval.saturating_add(5),
                "expired_token" => return Err(ErrorCode::SignInExpired.into()),
                "access_denied" => return Err(ErrorCode::SignInDenied.into()),
                _ => return Err(ErrorCode::SignInFailed.into()),
            }
        }
    }

    async fn access(&self, id: Uuid, product: Product) -> Result<Secret> {
        // Serialize refreshes across all audiences because Logto rotates the
        // refresh token. Release the lock before sending the business request.
        let mut current = self.session.lock().await;
        let session = current
            .as_mut()
            .filter(|s| s.id == id)
            .ok_or(ErrorCode::CredentialExpired)?;
        let now = Instant::now();
        if let Some((expiry, token)) = session.access.get(&product)
            && *expiry > now
        {
            return Ok(token.clone());
        }
        let response = self
            .form(
                "oidc/token",
                &[
                    ("client_id", &self.config()?.app_id),
                    ("grant_type", "refresh_token"),
                    ("refresh_token", session.refresh.expose()),
                    ("resource", product.api()),
                ],
            )
            .await?;
        if !response.success {
            if response.json::<Rejection>()?.error == "invalid_grant" {
                *current = None;
                return Err(ErrorCode::CredentialExpired.into());
            }
            return Err(ErrorCode::SignInFailed.into());
        }
        let token: Token = response.json()?;
        if let Some(refresh) = token.refresh_token {
            session.refresh = refresh;
        }
        if token.access_token.expose().is_empty() || token.expires_in == 0 {
            return Err(ErrorCode::SignInFailed.into());
        }
        let expiry = now + Duration::from_secs(token.expires_in.min(86400).saturating_sub(30));
        session
            .access
            .insert(product, (expiry, token.access_token.clone()));
        Ok(token.access_token)
    }
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Status {
    configured: bool,
    session: Option<Uuid>,
}

#[tauri::command]
pub async fn sand_status(sand: State<'_, Sand>) -> Result<Status> {
    Ok(Status {
        configured: sand.config.is_some(),
        session: sand.session.lock().await.as_ref().map(|s| s.id),
    })
}

#[tauri::command]
pub async fn sand_sign_in(
    app: AppHandle,
    sand: State<'_, Sand>,
    code: tauri::ipc::Channel<String>,
) -> Result<Uuid> {
    let id = Uuid::now_v7();
    *sand.attempt.lock().await = Some(id);
    let device = sand.device().await?;
    {
        let current = sand.attempt.lock().await;
        if *current != Some(id) {
            return Err(ErrorCode::SignInCanceled.into());
        }
        code.send(device.user_code.clone())
            .map_err(|_| ErrorCode::SignInCanceled)?;
        let page = device
            .verification_uri_complete
            .as_ref()
            .unwrap_or(&device.verification_uri);
        app.opener()
            .open_url(page.clone(), None::<&str>)
            .map_err(|_| ErrorCode::BrowserUnavailable)?;
    }
    sand.poll(id, device).await
}

#[tauri::command]
pub async fn sand_sign_out(sand: State<'_, Sand>) -> Result<()> {
    *sand.attempt.lock().await = None;
    *sand.session.lock().await = None;
    Ok(())
}

#[tauri::command]
pub fn sand_console(app: AppHandle, product: Product, organization_id: Option<Uuid>) -> Result<()> {
    app.opener()
        .open_url(product.console(organization_id), None::<&str>)
        .map_err(|_| ErrorCode::BrowserUnavailable.into())
}

#[derive(Serialize)]
pub struct Reply {
    status: u16,
    body: String,
}

#[tauri::command]
pub async fn sand_rpc(
    sand: State<'_, Sand>,
    session: Uuid,
    path: String,
    body: Value,
) -> Result<Reply> {
    let product = Product::procedure(&path)?;
    let credential = sand.access(session, product).await?;
    let response = sand
        .http()?
        .send_any(Request {
            method: Method::POST,
            url: Url::parse(&format!("{}{path}", product.api()))
                .map_err(|_| ErrorCode::Internal)?,
            credential: Some(&credential),
            allow_http: false,
            body: Some(Body::Rpc(body)),
        })
        .await?;
    let status = response.status.as_u16();
    tracing::info!(?product, procedure = path, status, "Sand RPC");
    if status == 401 {
        let mut current = sand.session.lock().await;
        if current.as_ref().is_some_and(|s| s.id == session) {
            *current = None;
        }
        return Err(ErrorCode::CredentialExpired.into());
    }
    if response.status.is_redirection() {
        return Err(ErrorCode::RedirectRefused.into());
    }
    Ok(Reply {
        status,
        body: String::from_utf8(response.response.into_bytes())
            .map_err(|_| ErrorCode::UnreadableResponse)?,
    })
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::http::{
        Limits,
        testing::{Fixture, ok, respond},
    };

    #[test]
    fn console_preserves_the_selected_organization() {
        let id = Uuid::nil();
        for (product, path) in [
            (Product::SandCrew, "sandcrew"),
            (Product::SandRun, "sandrun"),
            (Product::OwnSand, "ownsand"),
        ] {
            assert_eq!(
                product.console(None),
                format!("https://console.delino.io/products/{path}")
            );
            assert_eq!(
                product.console(Some(id)),
                format!("https://console.delino.io/orgs/{id}/{path}")
            );
        }
    }

    fn sand(fixture: &Fixture) -> Sand {
        let mut sand = Sand::new(HttpClient::new(Limits::default()));
        sand.config = Some(Config {
            tenant: fixture.url.clone(),
            app_id: "native".into(),
        });
        sand
    }

    #[test]
    fn accepts_only_known_procedures_and_the_configured_login_origin() {
        for path in [
            "/delino.sandcrew.v1.SessionService/DeleteSession",
            "https://other.test/",
            "/delino.ownsand.v1.DeviceService/ListDevices?redirect",
        ] {
            assert!(Product::procedure(path).is_err());
        }
        assert_eq!(
            Product::procedure("/delino.sandrun.v1.WorkService/ListRequests").unwrap(),
            Product::SandRun
        );
        assert!(Config::new("http://tenant.test", "native").is_none());
        assert!(Config::new("https://tenant.test", "").is_none());
        let config = Config::new("https://tenant.test", "native").unwrap();
        assert!(config.verify(&Url::parse("https://tenant.test/activate").unwrap()));
        for url in [
            "https://tenant.test.example",
            "https://login@tenant.test/",
            "https://tenant.test:3000/",
        ] {
            assert!(!config.verify(&Url::parse(url).unwrap()));
        }
    }

    #[test]
    fn resumes_device_authorization_after_a_dropped_connection() {
        let fixture = Fixture::with_url(|url| {
            vec![
                ok(
                    json!({"verification_uri":url,"user_code":"ABCD","device_code":"device","expires_in":60,"interval":1}),
                ),
                // Close the first poll's connection without a response.
                String::new(),
                respond(400, &[], r#"{"error":"authorization_pending"}"#),
                ok(json!({"refresh_token":"granted"})),
            ]
        });
        let sand = sand(&fixture);
        tauri::async_runtime::block_on(async {
            let id = Uuid::now_v7();
            *sand.attempt.lock().await = Some(id);
            let device = sand.device().await.unwrap();
            assert_eq!(sand.poll(id, device).await.unwrap(), id);
            assert_eq!(sand.session.lock().await.as_ref().unwrap().id, id);
        });
        let requests = fixture.received();
        assert_eq!(requests.len(), 4);
        for poll in &requests[1..] {
            assert_eq!(poll.line, "POST /oidc/token");
            assert!(poll.body.contains("device_code=device"));
        }
    }

    #[test]
    fn rotates_refresh_tokens_and_keeps_audiences_separate() {
        let fixture = Fixture::with_url(|url| {
            vec![
                ok(
                    json!({"verification_uri":url,"user_code":"ABCD","device_code":"device","expires_in":60,"interval":1}),
                ),
                ok(json!({"refresh_token":"first"})),
                ok(json!({"access_token":"crew","refresh_token":"second","expires_in":300})),
                ok(json!({"access_token":"run","expires_in":300})),
                respond(400, &[], r#"{"error":"invalid_grant"}"#),
            ]
        });
        let sand = sand(&fixture);
        tauri::async_runtime::block_on(async {
            let id = Uuid::now_v7();
            *sand.attempt.lock().await = Some(id);
            let device = sand.device().await.unwrap();
            sand.poll(id, device).await.unwrap();
            assert_eq!(
                sand.access(Uuid::nil(), Product::SandCrew)
                    .await
                    .unwrap_err()
                    .code,
                ErrorCode::CredentialExpired
            );
            for _ in 0..2 {
                assert_eq!(
                    sand.access(id, Product::SandCrew).await.unwrap().expose(),
                    "crew"
                );
            }
            assert_eq!(
                sand.access(id, Product::SandRun).await.unwrap().expose(),
                "run"
            );
            assert_eq!(
                sand.access(id, Product::OwnSand).await.unwrap_err().code,
                ErrorCode::CredentialExpired
            );
            assert!(sand.session.lock().await.is_none());
        });
        let requests = fixture.received();
        assert_eq!(requests.len(), 5);
        assert_eq!(requests[0].body.matches("resource=").count(), 3);
        assert!(requests[1].body.contains("device_code=device"));
        assert!(requests[2].body.contains("refresh_token=first"));
        assert!(requests[3].body.contains("refresh_token=second"));
        assert!(requests[3].body.contains("sandrun.api.delino.io"));
    }
}
