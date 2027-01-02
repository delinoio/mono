// SPDX-License-Identifier: Apache-2.0
//! Browser sign-in and the permission boundary for the bundled UI.
use std::{collections::HashMap, time::Duration};

use native_session::{Sessions, TokenLifetime, login};
use reqwest::{Client, Response};
use serde::Deserialize;
use serde_json::{Value, json};
use tauri::{AppHandle, State};
use tauri_plugin_opener::OpenerExt;
use tokio::sync::Mutex;
use url::Url;
use uuid::Uuid;
use zeroize::Zeroizing;

type Secret = Zeroizing<String>;
type Result<T> = std::result::Result<T, &'static str>;
const FAILED: &str = "sign_in_failed";
const CANCELED: &str = "sign_in_canceled";
const UNAVAILABLE: &str = "unavailable";
const EXPIRED: &str = "unauthenticated";
const LINO: &str = "https://lino.api.delino.io";
#[cfg(any(target_os = "macos", windows))]
const OWNSAND: &str = "https://ownsand.api.delino.io";
#[cfg(any(target_os = "macos", windows))]
const SANDRUN: &str = "https://sandrun.api.delino.io";
#[cfg(any(target_os = "macos", windows))]
const SANDCREW: &str = "https://sandcrew.api.delino.io";

fn resource(path: &str) -> Option<&'static str> {
    let (service, method) = path.strip_prefix('/')?.split_once('/')?;
    match (service, method) {
        (
            "delino.lino.v1.LinoService",
            "GetHome" | "SendMessage" | "UpdateTask" | "UpdateSettings" | "MarkRead" | "SaveMemory"
            | "ListMemories" | "GetMemory" | "UpdateMemory" | "DeleteMemory",
        ) => Some(LINO),
        #[cfg(any(target_os = "macos", windows))]
        ("delino.lino.v1.LinoService", "ConfigureExecution") => Some(LINO),
        #[cfg(any(target_os = "macos", windows))]
        ("delino.ownsand.v1.OrganizationService", "ListOrganizations")
        | ("delino.ownsand.v1.BillingService", "GetBillingStatus")
        | (
            "delino.ownsand.v1.DeviceService",
            "GetDevice" | "ReplaceDeviceLimits" | "CreateEnrollmentToken",
        )
        | (
            "delino.ownsand.v1.SandboxService",
            "CreateSandbox" | "GetSandboxByCreateRequest" | "GetSandbox" | "DeleteSandbox",
        ) => Some(OWNSAND),
        #[cfg(any(target_os = "macos", windows))]
        ("delino.sandrun.v1.OwnSandLinkService", "GetOwnSandLink")
        | (
            "delino.sandrun.v1.RunnerProfileService",
            "ListRunnerProfiles" | "CreateRunnerProfile",
        ) => Some(SANDRUN),
        #[cfg(any(target_os = "macos", windows))]
        ("delino.sandcrew.v1.CredentialService", "ListVendorCredentials")
        | (
            "delino.sandcrew.v1.OrganizationService",
            "ListRunnerProfiles" | "GetOrganizationSettings" | "AllowRunnerProfile",
        ) => Some(SANDCREW),
        _ => None,
    }
}

struct Config {
    tenant: Url,
    client_id: &'static str,
}
impl Config {
    fn from_build() -> Option<Self> {
        let tenant = Url::parse(
            option_env!("TAURI_LINO_LOGTO_ENDPOINT").or(option_env!("LINO_LOGTO_ENDPOINT"))?,
        )
        .ok()?;
        let client_id = option_env!("TAURI_LINO_LOGTO_APP_ID")
            .or(option_env!("LINO_LOGTO_APP_ID"))?
            .trim();
        (web_url(&tenant)
            && tenant.path() == "/"
            && tenant.query().is_none()
            && tenant.fragment().is_none()
            && !client_id.is_empty())
        .then_some(Self { tenant, client_id })
    }

    fn client(&self) -> login::Client<'_> {
        login::Client {
            tenant: &self.tenant,
            client_id: self.client_id,
            mobile_redirect: "io.delino.lino://login/callback",
            #[cfg(any(mobile, target_os = "linux"))]
            scope: "openid offline_access lino:use",
            #[cfg(any(mobile, target_os = "linux"))]
            resources: &[LINO],
            #[cfg(any(target_os = "macos", windows))]
            scope: "openid offline_access lino:use ownsand:use sandrun:use sandcrew:use",
            #[cfg(any(target_os = "macos", windows))]
            resources: &[LINO, OWNSAND, SANDRUN, SANDCREW],
        }
    }
}

fn web_url(url: &Url) -> bool {
    url.scheme() == "https"
        && url.host().is_some()
        && url.username().is_empty()
        && url.password().is_none()
}

fn login_error(error: login::Error) -> &'static str {
    match error {
        login::Error::Canceled | login::Error::Denied => CANCELED,
        login::Error::Expired => "sign_in_expired",
        _ => FAILED,
    }
}

#[derive(Deserialize)]
struct Token {
    access_token: Secret,
    refresh_token: Option<Secret>,
    expires_in: u64,
}

#[derive(Default)]
struct SessionData {
    #[cfg(target_os = "ios")]
    owner: Option<String>,
    tokens: HashMap<&'static str, (TokenLifetime, Secret)>,
}

pub struct Auth {
    client: Client,
    config: Option<Config>,
    pub(crate) login: login::Login,
    session: Mutex<Sessions<SessionData>>,
}

pub async fn read_bytes(mut response: Response, max: usize) -> Result<Vec<u8>> {
    let mut body = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(|_| UNAVAILABLE)? {
        if chunk.len() > max - body.len() {
            return Err("response_too_large");
        }
        body.extend_from_slice(&chunk);
    }
    Ok(body)
}

impl Auth {
    pub fn new() -> reqwest::Result<Self> {
        #[cfg(not(target_os = "ios"))]
        let _ = rustls_provider::install_default();
        let builder = Client::builder();
        #[cfg(target_os = "android")]
        let builder = builder.tls_certs_only(
            webpki_root_certs::TLS_SERVER_ROOT_CERTS
                .iter()
                .map(|root| reqwest::Certificate::from_der(root))
                .collect::<reqwest::Result<Vec<_>>>()?,
        );
        let config = Config::from_build();
        let session = Sessions::new(
            "io.delino.lino.logto",
            config.as_ref().map(|c| (c.tenant.as_str(), c.client_id)),
        );
        Ok(Self {
            client: builder
                .https_only(true)
                .redirect(reqwest::redirect::Policy::none())
                .connect_timeout(Duration::from_secs(10))
                .timeout(Duration::from_secs(90))
                .build()?,
            config,
            login: login::Login::default(),
            session: Mutex::new(session),
        })
    }

    fn config(&self) -> Result<&Config> {
        self.config.as_ref().ok_or("sign_in_unavailable")
    }

    async fn form(&self, path: &str, data: &[(&str, &str)]) -> Result<Value> {
        let url = self.config()?.tenant.join(path).map_err(|_| FAILED)?;
        let response = self
            .client
            .post(url)
            .timeout(Duration::from_secs(20))
            .form(data)
            .send()
            .await
            .map_err(|_| UNAVAILABLE)?;
        let status = response.status();
        if status.is_server_error() {
            return Err(UNAVAILABLE);
        }
        let body: Value = serde_json::from_slice(&read_bytes(response, 1024 * 1024).await?)
            .map_err(|_| FAILED)?;
        if !status.is_success() && !body["error"].is_string() {
            return Err(FAILED);
        }
        Ok(body)
    }

    async fn authorize(
        &self,
        open: impl FnOnce(Url) -> std::result::Result<(), login::Error>,
    ) -> Result<Uuid> {
        let client = self.config()?.client();
        let authorization = self
            .login
            .authorize(&client, open)
            .await
            .map_err(login_error)?;
        let response = self
            .form("oidc/token", &authorization.fields(&client))
            .await?;
        if response.get("error").is_some() {
            return Err(FAILED);
        }
        let refresh = Zeroizing::new(
            response["refresh_token"]
                .as_str()
                .filter(|v| !v.is_empty())
                .ok_or(FAILED)?
                .to_owned(),
        );
        let mut session = self.session.lock().await;
        let id = self.login.finish(authorization).map_err(login_error)?;
        session.start(id, refresh).map_err(|_| UNAVAILABLE)?;
        Ok(id)
    }

    async fn access(&self, id: Uuid, audience: &'static str) -> Result<Secret> {
        // Logto rotates the refresh token. Only one resource can refresh at a
        // time.
        let mut current = self.session.lock().await;
        let session = current.get(id).ok_or(EXPIRED)?;
        let issued = TokenLifetime::start();
        if let Some((expiry, access)) = session.data.tokens.get(audience)
            && expiry.valid()
        {
            return Ok(access.clone());
        }
        let data = self
            .form(
                "oidc/token",
                &[
                    ("client_id", self.config()?.client_id),
                    ("refresh_token", session.refresh()),
                    ("grant_type", "refresh_token"),
                    ("resource", audience),
                ],
            )
            .await?;
        if data["error"] == "invalid_grant" {
            current.expire(id);
            return Err(EXPIRED);
        }
        let token: Token = serde_json::from_value(data).map_err(|_| UNAVAILABLE)?;
        if token.refresh_token.as_ref().is_some_and(|r| r.is_empty()) {
            return Err(UNAVAILABLE);
        }
        current
            .rotate(token.refresh_token)
            .map_err(|_| UNAVAILABLE)?;
        if token.access_token.is_empty() || token.expires_in == 0 {
            return Err(UNAVAILABLE);
        }
        current.get(id).ok_or(EXPIRED)?.data.tokens.insert(
            audience,
            (
                issued.with_lifetime(token.expires_in),
                token.access_token.clone(),
            ),
        );
        Ok(token.access_token)
    }
}

#[tauri::command]
pub async fn lino_status(auth: State<'_, Auth>) -> Result<Value> {
    let session_id = auth
        .session
        .lock()
        .await
        .status()
        .map_err(|_| UNAVAILABLE)?;
    Ok(json!({
        "platform": std::env::consts::OS,
        "configured": auth.config.is_some(),
        "sessionId": session_id,
    }))
}
#[tauri::command]
pub async fn lino_sign_in(app: AppHandle, auth: State<'_, Auth>) -> Result<Uuid> {
    let result = auth
        .authorize(|url| {
            app.opener()
                .open_url(url, None::<&str>)
                .map_err(|_| login::Error::Browser)
        })
        .await;
    if let Err(reason) = result {
        tracing::warn!(reason, "login_failed")
    }
    #[cfg(desktop)]
    if result.is_ok() {
        use tauri::Manager;
        if let Some(window) = app.get_webview_window("main") {
            let _ = window.show();
            let _ = window.unminimize();
            let _ = window.set_focus();
        }
    }
    result
}
#[tauri::command]
pub async fn lino_sign_out(auth: State<'_, Auth>) -> Result<()> {
    auth.login.cancel();
    auth.session.lock().await.clear().map_err(|_| UNAVAILABLE)
}

#[tauri::command]
pub fn lino_open(app: AppHandle, url: Url) -> Result<()> {
    if !web_url(&url) {
        return Err("invalid_request");
    }
    app.opener()
        .open_url(url, None::<&str>)
        .map_err(|_| UNAVAILABLE)
}

fn rpc_error(code: &str) -> Value {
    json!({"code":code,"message":code,"details":[]})
}

#[tauri::command]
pub async fn lino_rpc(
    auth: State<'_, Auth>,
    session_id: Uuid,
    procedure: String,
    message: Value,
) -> std::result::Result<Value, Value> {
    let audience = resource(&procedure).ok_or_else(|| rpc_error("permission_denied"))?;
    let token = auth.access(session_id, audience).await.map_err(rpc_error)?;
    let response = auth
        .client
        .post(format!("{audience}{procedure}"))
        .bearer_auth(token.as_str())
        .header("Connect-Protocol-Version", "1")
        .json(&message)
        .send()
        .await
        .map_err(|_| rpc_error(UNAVAILABLE))?;
    let status = response.status();
    tracing::info!(procedure, status = status.as_u16(), "lino_rpc");
    let mut current = auth.session.lock().await;
    if current.get(session_id).is_none() {
        return Err(rpc_error(EXPIRED));
    }
    if status.as_u16() == 401 {
        current.expire(session_id);
        return Err(rpc_error(EXPIRED));
    }
    drop(current);
    let body = read_bytes(response, 32 * 1024 * 1024)
        .await
        .map_err(rpc_error)?;
    let value: Value = serde_json::from_slice(&body).map_err(|_| rpc_error(UNAVAILABLE))?;
    if status.is_success() {
        #[cfg(target_os = "ios")]
        if procedure == "/delino.lino.v1.LinoService/GetHome" {
            let mut current = auth.session.lock().await;
            let session = current.get(session_id).ok_or_else(|| rpc_error(EXPIRED))?;
            session.data.owner = value["userId"].as_str().map(String::from);
        }
        Ok(value)
    } else if value["code"].is_string() {
        Err(value)
    } else {
        Err(rpc_error(UNAVAILABLE))
    }
}

#[cfg(target_os = "ios")]
impl Auth {
    pub async fn share_owner(&self, id: Uuid) -> std::result::Result<String, Value> {
        self.session
            .lock()
            .await
            .get(id)
            .and_then(|session| session.data.owner.clone())
            .filter(|owner| !owner.is_empty())
            .ok_or_else(|| rpc_error(EXPIRED))
    }
}

#[cfg(test)]
mod tests {
    mod provider;

    use super::*;
    #[test]
    fn allowlist_rejects_untrusted_origins_and_routes() {
        assert_eq!(resource("/delino.lino.v1.LinoService/GetHome"), Some(LINO));
        #[cfg(any(target_os = "macos", windows))]
        assert_eq!(
            resource("/delino.ownsand.v1.DeviceService/GetDevice"),
            Some(OWNSAND)
        );
        #[cfg(any(target_os = "macos", windows))]
        assert_eq!(
            resource("/delino.sandrun.v1.OwnSandLinkService/GetOwnSandLink"),
            Some(SANDRUN)
        );
        #[cfg(any(target_os = "macos", windows))]
        assert_eq!(
            resource("/delino.sandcrew.v1.OrganizationService/AllowRunnerProfile"),
            Some(SANDCREW)
        );
        #[cfg(any(mobile, target_os = "linux"))]
        for path in [
            "/delino.lino.v1.LinoService/ConfigureExecution",
            "/delino.ownsand.v1.DeviceService/GetDevice",
            "/delino.sandrun.v1.OwnSandLinkService/GetOwnSandLink",
            "/delino.sandcrew.v1.OrganizationService/ListRunnerProfiles",
            "/delino.sandcrew.v1.OrganizationService/AllowRunnerProfile",
        ] {
            assert_eq!(resource(path), None);
        }
        for p in [
            "https://example.org",
            "/delino.lino.v1.LinoService/GetHome?x",
            "/delino.ownsand.v1.DeviceService/RemoveDevice",
            "/delino.ownsand.v1.OrganizationService/CreateOrganization",
            "/delino.ownsand.v1.MemberService/ListMembers",
            "/delino.ownsand.v1.MemberService/AcceptInvitation",
            "/delino.ownsand.v1.ApiKeyService/CreateApiKey",
            "/delino.sandrun.v1.OrganizationService/CreateOrganization",
            "/delino.sandrun.v1.OwnSandLinkService/SetOwnSandLink",
            "/delino.sandcrew.v1.OrganizationService/UpdateOrganizationSettings",
            "//delino.lino.v1.LinoService/GetHome",
        ] {
            assert_eq!(resource(p), None)
        }
        let cfg = Config {
            tenant: Url::parse("https://auth.delino.io").unwrap(),
            client_id: "native",
        };
        let client = cfg.client();
        #[cfg(any(target_os = "macos", windows))]
        assert_eq!(client.resources, &[LINO, OWNSAND, SANDRUN, SANDCREW]);
        #[cfg(any(mobile, target_os = "linux"))]
        assert_eq!(client.resources, &[LINO]);
        assert!(client.scope.contains("offline_access"));
    }
}
