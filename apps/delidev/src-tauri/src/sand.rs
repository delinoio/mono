// SPDX-License-Identifier: Apache-2.0
//! The native transport owns the Logto credentials. The bundled UI
//! supplies a Connect procedure and its JSON message, never an API origin.

use std::{
    collections::HashMap,
    time::{Duration, Instant},
};

use native_session::{Sessions, TokenLifetime};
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

const DEVICE_SCOPES: &str = "openid offline_access accounts:organizations accounts:billing \
                             sandcrew:use sandrun:use ownsand:use sandflow:use gateway:manage";

/// Hosts allowed for external system-browser handoffs (checkout, invoices,
/// GitHub App installation, and Account Center fallback).
const ALLOWED_EXTERNAL_HOSTS: &[&str] = &[
    "accounts.delino.io",
    "billing.stripe.com",
    "buy.stripe.com",
    "checkout.polar.sh",
    "github.com",
    "invoice.stripe.com",
    "polar.sh",
    "sandbox-api.polar.sh",
];

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Product {
    Accounts,
    SandCrew,
    SandRun,
    OwnSand,
    SandFlow,
    Gateway,
}

impl Product {
    fn api(self) -> &'static str {
        match self {
            Self::Accounts => "https://accounts.api.delino.io",
            Self::SandCrew => "https://sandcrew.api.delino.io",
            Self::SandRun => "https://sandrun.api.delino.io",
            Self::OwnSand => "https://ownsand.api.delino.io",
            Self::SandFlow => "https://sandflow.api.delino.io",
            Self::Gateway => "https://gateway.api.delino.io",
        }
    }

    fn console(self, organization_id: Option<Uuid>) -> String {
        if self == Self::Accounts {
            return "https://accounts.delino.io".into();
        }
        let product = match self {
            Self::Accounts => unreachable!(),
            Self::SandCrew => "sandcrew",
            Self::SandRun => "sandrun",
            Self::OwnSand => "ownsand",
            Self::SandFlow => "sandflow",
            Self::Gateway => "gateway",
        };
        match organization_id {
            Some(id) => format!("https://console.delino.io/orgs/{id}/{product}"),
            None => format!("https://console.delino.io/products/{product}"),
        }
    }

    fn procedure(path: &str) -> Result<Self> {
        match path {
            // Delino Accounts (organizations, directory, profile, billing,
            // credits)
            "/delino.accounts.v1.AccountService/GetProfile"
            | "/delino.accounts.v1.AccountService/UpdateProfile"
            | "/delino.accounts.v1.AccountService/GetPreferences"
            | "/delino.accounts.v1.AccountService/UpdatePreferences"
            | "/delino.accounts.v1.AccountService/GetAccountDeletionStatus"
            | "/delino.accounts.v1.AccountService/RequestDataExport"
            | "/delino.accounts.v1.AccountService/DeleteAccount"
            | "/delino.accounts.v1.OrganizationService/EnsurePersonalOrganization"
            | "/delino.accounts.v1.OrganizationService/CreateOrganization"
            | "/delino.accounts.v1.OrganizationService/ListOrganizations"
            | "/delino.accounts.v1.OrganizationService/GetOrganization"
            | "/delino.accounts.v1.OrganizationService/RenameOrganization"
            | "/delino.accounts.v1.OrganizationService/DeleteOrganization"
            | "/delino.accounts.v1.OrganizationService/ListOrganizationMembers"
            | "/delino.accounts.v1.OrganizationService/InviteOrganizationMember"
            | "/delino.accounts.v1.OrganizationService/RevokeOrganizationInvitation"
            | "/delino.accounts.v1.OrganizationService/AcceptOrganizationInvitation"
            | "/delino.accounts.v1.OrganizationService/SetOrganizationRole"
            | "/delino.accounts.v1.OrganizationService/RemoveOrganizationMember"
            | "/delino.accounts.v1.OrganizationService/TransferOrganizationOwnership"
            | "/delino.accounts.v1.OrganizationService/SetProductAccess"
            | "/delino.accounts.v1.OrganizationService/RevokeProductAccess"
            | "/delino.accounts.v1.BillingAccountService/CreateBillingAccount"
            | "/delino.accounts.v1.BillingAccountService/GetBillingAccount"
            | "/delino.accounts.v1.BillingAccountService/ListBillingAccounts"
            | "/delino.accounts.v1.BillingAccountService/UpdateBillingAccount"
            | "/delino.accounts.v1.BillingAccountService/DeleteBillingAccount"
            | "/delino.accounts.v1.BillingAccountService/CreateInvitation"
            | "/delino.accounts.v1.BillingAccountService/ListInvitations"
            | "/delino.accounts.v1.BillingAccountService/RevokeInvitation"
            | "/delino.accounts.v1.BillingAccountService/AcceptInvitation"
            | "/delino.accounts.v1.BillingAccountService/ListMembers"
            | "/delino.accounts.v1.BillingAccountService/UpdateMemberRole"
            | "/delino.accounts.v1.BillingAccountService/RemoveMember"
            | "/delino.accounts.v1.BillingAccountService/TransferOwnership"
            | "/delino.accounts.v1.CreditService/GetBalance"
            | "/delino.accounts.v1.CreditService/ListLedgerEntries"
            | "/delino.accounts.v1.CreditService/GetSubscription"
            | "/delino.accounts.v1.CreditService/StartSubscription"
            | "/delino.accounts.v1.CreditService/CancelSubscription"
            | "/delino.accounts.v1.CreditService/ResumeSubscription"
            | "/delino.accounts.v1.CreditService/CreateTopUp"
            | "/delino.accounts.v1.CreditService/GetAutoTopUpSettings"
            | "/delino.accounts.v1.CreditService/UpdateAutoTopUpSettings"
            | "/delino.accounts.v1.CreditService/GetAlertSettings"
            | "/delino.accounts.v1.CreditService/UpdateAlertSettings"
            | "/delino.accounts.v1.CreditService/ListInvoices"
            | "/delino.accounts.v1.CreditService/GetInvoiceUrl"
            | "/delino.accounts.v1.BillingUsageService/ListLinkedOrganizations"
            | "/delino.accounts.v1.BillingUsageService/ListUsageSummary" => Ok(Self::Accounts),

            // SandCrew (coding agent sessions, credentials, session secrets,
            // org settings)
            "/delino.sandcrew.v1.OrganizationService/ListOrganizations"
            | "/delino.sandcrew.v1.OrganizationService/GetOrganizationSettings"
            | "/delino.sandcrew.v1.OrganizationService/UpdateOrganizationSettings"
            | "/delino.sandcrew.v1.OrganizationService/ListRunnerProfiles"
            | "/delino.sandcrew.v1.SessionService/ListSessions"
            | "/delino.sandcrew.v1.SessionService/GetSession"
            | "/delino.sandcrew.v1.SessionService/CreateSession"
            | "/delino.sandcrew.v1.SessionService/RestartSessionFromTranscript"
            | "/delino.sandcrew.v1.SessionService/DeleteSession"
            | "/delino.sandcrew.v1.SessionService/ResumeSession"
            | "/delino.sandcrew.v1.SessionService/ListSessionEvents"
            | "/delino.sandcrew.v1.SessionService/SendMessage"
            | "/delino.sandcrew.v1.SessionService/AnswerPermission"
            | "/delino.sandcrew.v1.SessionService/CancelTurn"
            | "/delino.sandcrew.v1.SessionService/SetSessionMode"
            | "/delino.sandcrew.v1.SessionService/SetSessionConfigOption"
            | "/delino.sandcrew.v1.SessionService/GetAgentOptions"
            | "/delino.sandcrew.v1.CredentialService/SetVendorCredential"
            | "/delino.sandcrew.v1.CredentialService/ListVendorCredentials"
            | "/delino.sandcrew.v1.CredentialService/DeleteVendorCredential"
            | "/delino.sandcrew.v1.CredentialService/SetSessionSecret"
            | "/delino.sandcrew.v1.CredentialService/ListSessionSecrets"
            | "/delino.sandcrew.v1.CredentialService/DeleteSessionSecret" => Ok(Self::SandCrew),

            // SandRun (work queue, runners, dev sessions, profiles,
            // integrations, keys, audit)
            "/delino.sandrun.v1.OrganizationService/ListOrganizations"
            | "/delino.sandrun.v1.OrganizationService/GetOrganization"
            | "/delino.sandrun.v1.OrganizationService/UpdateOrganizationSettings"
            | "/delino.sandrun.v1.WorkService/ListRequests"
            | "/delino.sandrun.v1.WorkService/GetRequest"
            | "/delino.sandrun.v1.WorkService/CancelRequest"
            | "/delino.sandrun.v1.WorkService/ListRunners"
            | "/delino.sandrun.v1.WorkService/GetRunner"
            | "/delino.sandrun.v1.WorkService/DeleteRunner"
            | "/delino.sandrun.v1.WorkService/GetCapacity"
            | "/delino.sandrun.v1.DevSessionService/ListDevSessionProfiles"
            | "/delino.sandrun.v1.DevSessionService/CreateDevSession"
            | "/delino.sandrun.v1.DevSessionService/GetDevSession"
            | "/delino.sandrun.v1.DevSessionService/ListDevSessions"
            | "/delino.sandrun.v1.DevSessionService/DeleteDevSession"
            | "/delino.sandrun.v1.DevSessionService/PauseDevSession"
            | "/delino.sandrun.v1.DevSessionService/ResumeDevSession"
            | "/delino.sandrun.v1.RunnerProfileService/CreateRunnerProfile"
            | "/delino.sandrun.v1.RunnerProfileService/GetRunnerProfile"
            | "/delino.sandrun.v1.RunnerProfileService/ListRunnerProfiles"
            | "/delino.sandrun.v1.RunnerProfileService/UpdateRunnerProfile"
            | "/delino.sandrun.v1.RunnerProfileService/DeleteRunnerProfile"
            | "/delino.sandrun.v1.GitHubService/CreateGitHubInstallUrl"
            | "/delino.sandrun.v1.GitHubService/LinkGitHubInstallation"
            | "/delino.sandrun.v1.GitHubService/ListGitHubInstallations"
            | "/delino.sandrun.v1.GitHubService/ListGitHubRunnerGroups"
            | "/delino.sandrun.v1.GitHubService/UpdateGitHubInstallation"
            | "/delino.sandrun.v1.GitHubService/UnlinkGitHubInstallation"
            | "/delino.sandrun.v1.OwnSandLinkService/SetOwnSandLink"
            | "/delino.sandrun.v1.OwnSandLinkService/GetOwnSandLink"
            | "/delino.sandrun.v1.OwnSandLinkService/RemoveOwnSandLink"
            | "/delino.sandrun.v1.AgentIntegrationService/CreateAgentIntegration"
            | "/delino.sandrun.v1.AgentIntegrationService/GetAgentIntegration"
            | "/delino.sandrun.v1.AgentIntegrationService/ListAgentIntegrations"
            | "/delino.sandrun.v1.AgentIntegrationService/UpdateAgentIntegration"
            | "/delino.sandrun.v1.AgentIntegrationService/DeleteAgentIntegration"
            | "/delino.sandrun.v1.ApiKeyService/CreateApiKey"
            | "/delino.sandrun.v1.ApiKeyService/ListApiKeys"
            | "/delino.sandrun.v1.ApiKeyService/RevokeApiKey"
            | "/delino.sandrun.v1.AuditService/ListAuditEvents" => Ok(Self::SandRun),

            // OwnSand (devices, sandboxes, snapshots/templates, enrollment
            // tokens, keys, billing)
            "/delino.ownsand.v1.OrganizationService/ListOrganizations"
            | "/delino.ownsand.v1.OrganizationService/GetOrganization"
            | "/delino.ownsand.v1.DeviceService/CreateEnrollmentToken"
            | "/delino.ownsand.v1.DeviceService/ListEnrollmentTokens"
            | "/delino.ownsand.v1.DeviceService/RevokeEnrollmentToken"
            | "/delino.ownsand.v1.DeviceService/ListDevices"
            | "/delino.ownsand.v1.DeviceService/GetDevice"
            | "/delino.ownsand.v1.DeviceService/UpdateDeviceLimits"
            | "/delino.ownsand.v1.DeviceService/ReplaceDeviceLimits"
            | "/delino.ownsand.v1.DeviceService/RemoveDevice"
            | "/delino.ownsand.v1.DeviceService/GetAgentVersionPolicy"
            | "/delino.ownsand.v1.DeviceService/UpdateAgentVersionPolicy"
            | "/delino.ownsand.v1.SandboxService/CreateSandbox"
            | "/delino.ownsand.v1.SandboxService/GetSandbox"
            | "/delino.ownsand.v1.SandboxService/ListSandboxes"
            | "/delino.ownsand.v1.SandboxService/DeleteSandbox"
            | "/delino.ownsand.v1.SandboxService/PauseSandbox"
            | "/delino.ownsand.v1.SandboxService/ResumeSandbox"
            | "/delino.ownsand.v1.SandboxService/GetSandboxByCreateRequest"
            | "/delino.ownsand.v1.SnapshotService/CreateSnapshot"
            | "/delino.ownsand.v1.SnapshotService/GetSnapshot"
            | "/delino.ownsand.v1.SnapshotService/ListSnapshots"
            | "/delino.ownsand.v1.SnapshotService/DeleteSnapshot"
            | "/delino.ownsand.v1.SnapshotService/ExportSnapshot"
            | "/delino.ownsand.v1.SnapshotService/CreateTemplate"
            | "/delino.ownsand.v1.SnapshotService/ListTemplates"
            | "/delino.ownsand.v1.SnapshotService/DeleteTemplate"
            | "/delino.ownsand.v1.ApiKeyService/CreateApiKey"
            | "/delino.ownsand.v1.ApiKeyService/ListApiKeys"
            | "/delino.ownsand.v1.ApiKeyService/RevokeApiKey"
            | "/delino.ownsand.v1.BillingService/GetBillingStatus"
            | "/delino.ownsand.v1.BillingService/GetBillingUsage"
            | "/delino.ownsand.v1.BillingService/ListLinkableBillingAccounts"
            | "/delino.ownsand.v1.BillingService/LinkBillingAccount"
            | "/delino.ownsand.v1.BillingService/UnlinkBillingAccount" => Ok(Self::OwnSand),

            // SandFlow (workflows, runs, approval interventions, memory)
            "/delino.sandflow.v1.WorkflowService/ListRunnerProfiles"
            | "/delino.sandflow.v1.WorkflowService/SaveWorkflow"
            | "/delino.sandflow.v1.WorkflowService/ListWorkflows"
            | "/delino.sandflow.v1.WorkflowService/StartRun"
            | "/delino.sandflow.v1.WorkflowService/ListRuns"
            | "/delino.sandflow.v1.WorkflowService/GetRun"
            | "/delino.sandflow.v1.WorkflowService/Intervene"
            | "/delino.sandflow.v1.WorkflowService/SaveMemory"
            | "/delino.sandflow.v1.WorkflowService/ListMemory" => Ok(Self::SandFlow),

            // Delino Gateway (hosted management operations & hybrid
            // installations)
            "/delino.gateway.v1.ManagementService/Execute"
            | "/delino.gateway.v1.CloudService/RegisterInstallation"
            | "/delino.gateway.v1.CloudService/ListInstallations"
            | "/delino.gateway.v1.CloudService/GetInstallation"
            | "/delino.gateway.v1.CloudService/PublishPolicy"
            | "/delino.gateway.v1.CloudService/RotateInstallation"
            | "/delino.gateway.v1.CloudService/RevokeInstallation" => Ok(Self::Gateway),

            _ => Err(CommandError::invalid(Field::Resource)),
        }
    }
}

/// Validates an external URL before opening it in the system browser.
/// Only HTTPS URLs without embedded credentials on an allowlisted host pass.
fn verify_external_url(raw: &str) -> Result<Url> {
    let url = Url::parse(raw).map_err(|_| CommandError::invalid(Field::Resource))?;
    if url.scheme() != "https" || !url.username().is_empty() || url.password().is_some() {
        return Err(CommandError::invalid(Field::Resource));
    }
    let Some(host) = url.host_str() else {
        return Err(CommandError::invalid(Field::Resource));
    };
    let host = host.to_ascii_lowercase();
    if !ALLOWED_EXTERNAL_HOSTS.contains(&host.as_str()) {
        return Err(CommandError::invalid(Field::Resource));
    }
    Ok(url)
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

type AccessTokens = HashMap<Product, (TokenLifetime, Secret)>;

pub struct Sand {
    config: Option<Config>,
    http: Result<HttpClient>,
    session: Mutex<Sessions<AccessTokens>>,
    attempt: Mutex<Option<Uuid>>,
}

impl Sand {
    pub fn new(http: Result<HttpClient>) -> Self {
        let config = Config::from_build();
        let session = Sessions::new(
            "io.delino.delidev.logto",
            config
                .as_ref()
                .map(|c| (c.tenant.as_str(), c.app_id.as_str())),
        );
        Self {
            config,
            http,
            session: Mutex::new(session),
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
                    ("scope", DEVICE_SCOPES),
                    ("resource", Product::Accounts.api()),
                    ("resource", Product::SandCrew.api()),
                    ("resource", Product::SandRun.api()),
                    ("resource", Product::OwnSand.api()),
                    ("resource", Product::SandFlow.api()),
                    ("resource", Product::Gateway.api()),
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
                self.session
                    .lock()
                    .await
                    .start(id, grant.refresh_token.into_inner())
                    .map_err(|_| ErrorCode::StorageFailed)?;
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
        let session = current.get(id).ok_or(ErrorCode::CredentialExpired)?;
        let issued = TokenLifetime::start();
        if let Some((expiry, token)) = session.data.get(&product)
            && expiry.valid()
        {
            return Ok(token.clone());
        }
        let response = self
            .form(
                "oidc/token",
                &[
                    ("client_id", &self.config()?.app_id),
                    ("grant_type", "refresh_token"),
                    ("refresh_token", session.refresh()),
                    ("resource", product.api()),
                ],
            )
            .await?;
        if !response.success {
            if response.json::<Rejection>()?.error == "invalid_grant" {
                current.expire(id);
                return Err(ErrorCode::CredentialExpired.into());
            }
            return Err(ErrorCode::SignInFailed.into());
        }
        let token: Token = response.json()?;
        if token
            .refresh_token
            .as_ref()
            .is_some_and(|r| r.expose().is_empty())
        {
            return Err(ErrorCode::SignInFailed.into());
        }
        current
            .rotate(token.refresh_token.map(Secret::into_inner))
            .map_err(|_| ErrorCode::StorageFailed)?;
        if token.access_token.expose().is_empty() || token.expires_in == 0 {
            return Err(ErrorCode::SignInFailed.into());
        }
        let expiry = issued.with_lifetime(token.expires_in);
        current
            .get(id)
            .ok_or(ErrorCode::CredentialExpired)?
            .data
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
        session: sand
            .session
            .lock()
            .await
            .status()
            .map_err(|_| ErrorCode::StorageFailed)?,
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
    let mut attempt = sand.attempt.lock().await;
    *attempt = None;
    sand.session
        .lock()
        .await
        .clear()
        .map_err(|_| ErrorCode::StorageFailed.into())
}

#[tauri::command]
pub fn sand_console(app: AppHandle, product: Product, organization_id: Option<Uuid>) -> Result<()> {
    app.opener()
        .open_url(product.console(organization_id), None::<&str>)
        .map_err(|_| ErrorCode::BrowserUnavailable.into())
}

/// Opens an allowlisted external HTTPS URL (for example Polar checkout,
/// invoice PDF, or GitHub App installation) in the system browser.
#[tauri::command]
pub fn sand_open_external(app: AppHandle, url: String) -> Result<()> {
    let verified = verify_external_url(&url)?;
    app.opener()
        .open_url(verified, None::<&str>)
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
    organization_id: Option<Uuid>,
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
            organization_id,
            allow_http: false,
            body: Some(Body::Rpc(body)),
        })
        .await?;
    let status = response.status.as_u16();
    tracing::info!(?product, procedure = path, status, "Sand RPC");
    if status == 401 {
        sand.session.lock().await.expire(session);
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
    mod session;

    use serde_json::json;

    use super::*;
    use crate::http::{
        Limits,
        testing::{Fixture, ok, respond},
    };

    #[test]
    fn console_preserves_the_selected_organization() {
        let id = Uuid::nil();
        assert_eq!(
            Product::Accounts.console(None),
            "https://accounts.delino.io"
        );
        assert_eq!(
            Product::Accounts.console(Some(id)),
            "https://accounts.delino.io"
        );
        for (product, path) in [
            (Product::SandCrew, "sandcrew"),
            (Product::SandRun, "sandrun"),
            (Product::OwnSand, "ownsand"),
            (Product::SandFlow, "sandflow"),
            (Product::Gateway, "gateway"),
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
            "/delino.sandcrew.v1.SessionService/UnknownMethod",
            "/delino.accounts.v1.UsageService/ReportUsage",
            "/delino.ownsand.v1.AgentService/Enroll",
            "https://other.test/",
            "/delino.ownsand.v1.DeviceService/ListDevices?redirect",
        ] {
            assert!(
                Product::procedure(path).is_err(),
                "expected rejection for {path}"
            );
        }
        assert_eq!(
            Product::procedure("/delino.accounts.v1.OrganizationService/ListOrganizations")
                .unwrap(),
            Product::Accounts
        );
        assert_eq!(
            Product::procedure("/delino.sandcrew.v1.SessionService/DeleteSession").unwrap(),
            Product::SandCrew
        );
        assert_eq!(
            Product::procedure("/delino.sandrun.v1.WorkService/ListRequests").unwrap(),
            Product::SandRun
        );
        assert_eq!(
            Product::procedure("/delino.ownsand.v1.SandboxService/CreateSandbox").unwrap(),
            Product::OwnSand
        );
        assert_eq!(
            Product::procedure("/delino.sandflow.v1.WorkflowService/ListWorkflows").unwrap(),
            Product::SandFlow
        );
        assert_eq!(
            Product::procedure("/delino.gateway.v1.ManagementService/Execute").unwrap(),
            Product::Gateway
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
    fn external_url_validation_allows_only_verified_https_hosts() {
        for allowed in [
            "https://checkout.polar.sh/c/test-session",
            "https://github.com/apps/delino-sandrun/installations/new",
            "https://invoice.stripe.com/i/acct_123",
            "https://accounts.delino.io/billing",
        ] {
            assert!(
                verify_external_url(allowed).is_ok(),
                "expected allowed: {allowed}"
            );
        }
        for rejected in [
            "http://checkout.polar.sh/c/test",
            "https://evil.example/phish",
            "https://user@github.com/apps/test",
            "javascript:alert(1)",
            "file:///etc/passwd",
        ] {
            assert!(
                verify_external_url(rejected).is_err(),
                "expected rejected: {rejected}"
            );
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
            assert_eq!(sand.session.lock().await.status().unwrap(), Some(id));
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
                ok(json!({"access_token":"flow","expires_in":300})),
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
                sand.access(id, Product::SandFlow).await.unwrap().expose(),
                "flow"
            );
            assert_eq!(
                sand.access(id, Product::OwnSand).await.unwrap_err().code,
                ErrorCode::CredentialExpired
            );
            assert!(sand.session.lock().await.status().unwrap().is_none());
        });
        let requests = fixture.received();
        assert_eq!(requests.len(), 6);
        assert_eq!(requests[0].body.matches("resource=").count(), 6);
        assert!(requests[1].body.contains("device_code=device"));
        assert!(requests[2].body.contains("refresh_token=first"));
        assert!(requests[3].body.contains("refresh_token=second"));
        assert!(requests[3].body.contains("sandrun.api.delino.io"));
        assert!(requests[4].body.contains("sandflow.api.delino.io"));
    }
}
