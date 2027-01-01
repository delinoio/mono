// SPDX-License-Identifier: FSL-1.1-ALv2

//! Connect protobuf clients. Only fixed diagnostics cross the RPC boundary.
use std::{net::IpAddr, time::Duration};

use bytes::{Buf, BytesMut};
use prost::Message;
use reqwest::{Client, Response, Url};
use sandflow_worker::{Attempt, Response as ExecutionResponse};
use serde::Deserialize;
use tokio::{
    sync::Mutex,
    time::{Instant, timeout_at},
};

use crate::{Result, accounts, setting};

const LIMIT: usize = 8 << 20;
// SandCrew ends a transcript page with the item that reaches 8 MiB, and one
// item can have 5 MiB, so a valid page can be larger than other responses.
const TRANSCRIPT_PAGE_LIMIT: usize = 16 << 20;
pub type Call<T> = std::result::Result<T, &'static str>;
const FAILED: &str = "Execution service request failed.";
const INVALID: &str = "Invalid execution service response.";

pub type RpcResult<T> = std::result::Result<T, Error>;
pub type AttemptResult<T> = std::result::Result<T, AttemptError>;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Code {
    Aborted,
    AlreadyExists,
    DeadlineExceeded,
    ResourceExhausted,
    Unavailable,
    #[serde(other)]
    Other,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Error {
    Wire(Code),
    Transport,
    Timeout,
    DeadlineExpired,
    GatewayUnavailable,
    Interrupted,
    Invalid,
    Limit,
    Rejected,
    Local(&'static str),
}

impl Error {
    pub fn message(self) -> &'static str {
        match self {
            Self::Wire(Code::AlreadyExists) => "Command already admitted.",
            Self::Timeout => "Execution service timeout.",
            Self::Interrupted => "Execution stream interrupted.",
            Self::Invalid | Self::Limit => INVALID,
            Self::Local(message) => message,
            _ => FAILED,
        }
    }

    pub fn interrupted(self) -> bool {
        matches!(
            self,
            Self::Transport
                | Self::Timeout
                | Self::Interrupted
                | Self::Wire(Code::Unavailable | Code::DeadlineExceeded)
        )
    }

    pub fn log_pending(self, attempt_id: &str, operation: &str) {
        let code = match self {
            Self::Wire(Code::Aborted) => "aborted",
            Self::Wire(Code::AlreadyExists) => "already_exists",
            Self::Wire(Code::ResourceExhausted) => "resource_exhausted",
            Self::Wire(Code::DeadlineExceeded) | Self::Timeout => "deadline_exceeded",
            Self::Wire(Code::Unavailable) | Self::GatewayUnavailable => "unavailable",
            Self::Transport => "transport",
            Self::Interrupted => "interrupted",
            _ => "unknown",
        };
        tracing::warn!(attempt_id, operation, code, "sandflow_attempt_pending");
    }
}

fn transport(error: reqwest::Error) -> Error {
    if error.is_timeout() {
        Error::Timeout
    } else if error.is_builder() {
        Error::Invalid
    } else {
        Error::Transport
    }
}

pub fn retryable_poll(error: Error) -> bool {
    matches!(
        error,
        Error::Wire(
            Code::ResourceExhausted | Code::Unavailable | Code::DeadlineExceeded | Code::Aborted
        ) | Error::Transport
            | Error::Timeout
            | Error::GatewayUnavailable
    )
}

pub enum AttemptError {
    Final(&'static str),
    Pending {
        operation: &'static str,
        error: Error,
    },
}

impl From<&'static str> for AttemptError {
    fn from(error: &'static str) -> Self {
        Self::Final(error)
    }
}

impl AttemptError {
    pub fn response(self, saved: &Attempt) -> ExecutionResponse {
        match self {
            Self::Final(error) => ExecutionResponse::failed(error),
            Self::Pending { operation, error } => {
                error.log_pending(&saved.id, operation);
                ExecutionResponse {
                    pending: true,
                    session_id: saved.session_id.clone(),
                    device_id: saved.device_id.clone(),
                    state: saved.state.clone(),
                    ..Default::default()
                }
            }
        }
    }
}

#[derive(Deserialize)]
struct Failure {
    code: Code,
}

pub struct Clients {
    directory: Service,
    billing: Service,
    pub crew: Service,
    pub run: Service,
    pub own: Service,
}
#[derive(Clone)]
pub struct Service {
    grant: Option<String>,
    http: Client,
    base: String,
    resource: &'static str,
    scope: &'static str,
    token_url: Url,
    id: String,
    secret: String,
    cache: std::sync::Arc<Mutex<Option<(Instant, String)>>>,
}

fn endpoint(value: &str, origin: bool) -> Result<Url> {
    let url = Url::parse(value)?;
    let host = url.host_str().ok_or("invalid host")?;
    let local = host == "localhost"
        || host
            .trim_matches(['[', ']'])
            .parse::<IpAddr>()
            .is_ok_and(|ip| ip.is_loopback());
    if !(url.scheme() == "https" || (url.scheme() == "http" && local))
        || !url.username().is_empty()
        || url.password().is_some()
        || url.fragment().is_some()
        || url.query().is_some()
        || (origin && url.path() != "/")
    {
        return Err("invalid service origin".into());
    }
    Ok(url)
}

impl Clients {
    pub fn new() -> Result<Self> {
        let http = Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .retry(reqwest::retry::never())
            .build()?;
        Self::from_env(http, |key| std::env::var(key).ok()).inspect_err(|reason| {
            // from_env returns only fixed diagnostics with the setting name.
            tracing::error!(%reason, "sandflow_invalid_configuration");
        })
    }

    fn from_env(http: Client, read: impl Fn(&str) -> Option<String>) -> Result<Self> {
        let setting = |key: &str, fallback: &str| setting(read(key), fallback);
        let token_url = endpoint(&setting("LOGTO_TOKEN_ENDPOINT", ""), false)
            .map_err(|_| "invalid LOGTO_TOKEN_ENDPOINT")?;
        let id = setting("LOGTO_M2M_CLIENT_ID", "");
        if id.is_empty() || id.contains(char::is_whitespace) || id.contains(char::is_control) {
            return Err("invalid LOGTO_M2M_CLIENT_ID".into());
        }
        let secret = read("LOGTO_M2M_CLIENT_SECRET").unwrap_or_default();
        let secret = secret.trim_matches([' ', '\t', '\n', '\x0b', '\x0c', '\r']);
        if secret.is_empty() || secret.contains(char::is_control) {
            return Err("missing LOGTO_M2M_CLIENT_SECRET".into());
        }
        let accounts = endpoint(&setting("ACCOUNTS_API_URL", ""), true)
            .map_err(|_| "invalid ACCOUNTS_API_URL")?;
        let make =
            |origin: &Url, resource: &'static str, scope: &'static str, service: &str| Service {
                http: http.clone(),
                base: if service.is_empty() {
                    origin.to_string()
                } else {
                    format!("{origin}{service}/")
                },
                resource,
                scope,
                token_url: token_url.clone(),
                id: id.clone(),
                secret: secret.to_owned(),
                cache: Mutex::new(None).into(),
                grant: None,
            };
        Ok(Self {
            directory: make(
                &accounts,
                "https://accounts.api.delino.io",
                "accounts:product-access",
                "delino.accounts.v1.ProductAccessService",
            ),
            billing: make(
                &accounts,
                "https://accounts.api.delino.io",
                "accounts:report-usage",
                "delino.accounts.v1.UsageService",
            ),
            crew: make(
                &endpoint(
                    &setting("SANDCREW_API_URL", "https://sandcrew.api.delino.io"),
                    true,
                )
                .map_err(|_| "invalid SANDCREW_API_URL")?,
                "https://sandcrew.api.delino.io",
                "sandcrew:act-for-user",
                "delino.sandcrew.v1.SessionService",
            ),
            own: make(
                &endpoint(
                    &setting("OWNSAND_API_URL", "https://ownsand.api.delino.io"),
                    true,
                )
                .map_err(|_| "invalid OWNSAND_API_URL")?,
                "https://ownsand.api.delino.io",
                "ownsand:act-for-user",
                "",
            ),
            run: make(
                &endpoint(
                    &setting("SANDRUN_API_URL", "https://sandrun.api.delino.io"),
                    true,
                )
                .map_err(|_| "invalid SANDRUN_API_URL")?,
                "https://sandrun.api.delino.io",
                "sandrun:act-for-user",
                "delino.sandrun.v1.DevSessionService",
            ),
        })
    }

    pub async fn authorize(
        &self,
        user: &str,
        organization: &str,
        member: uuid::Uuid,
        turn_deadline: Instant,
    ) -> Call<()> {
        let directory = &self.directory;
        let request = accounts::CheckProductAccessRequest {
            user_id: user.into(),
            organization_id: organization.into(),
            product: accounts::Product::Sandflow.into(),
            delegating_client_id: String::new(),
        };
        let deadline = Instant::now() + Duration::from_secs(8);
        let grant: accounts::CheckProductAccessResponse = timeout_at(
            deadline,
            directory.call(
                deadline.min(turn_deadline),
                "",
                "CheckProductAccess",
                request,
            ),
        )
        .await
        .map_err(|_| FAILED)?
        .map_err(Error::message)?;
        if grant.membership_id != member.to_string()
            || !matches!(
                grant.role(),
                accounts::ProductRole::Admin | accounts::ProductRole::Member
            )
        {
            return Err(FAILED);
        }
        let billing = &self.billing;
        let service = accounts::ServiceId::Sandflow as i32;
        let deadline = Instant::now() + Duration::from_secs(8);
        let account: accounts::GetOrganizationBillingResponse = timeout_at(
            deadline,
            billing.call(
                deadline.min(turn_deadline),
                "",
                "GetOrganizationBilling",
                accounts::GetOrganizationBillingRequest {
                    service,
                    organization_id: organization.into(),
                },
            ),
        )
        .await
        .map_err(|_| FAILED)?
        .map_err(Error::message)?;
        let status = account.status.ok_or(FAILED)?;
        if status.service != service
            || status.organization_id != organization
            || status.status() != accounts::BillingStatus::Allowed
        {
            return Err("Workflow billing unavailable.");
        }
        Ok(())
    }
}

async fn body(mut response: Response, limit: usize) -> RpcResult<Vec<u8>> {
    if response
        .content_length()
        .is_some_and(|size| size > limit as u64)
    {
        return Err(Error::Limit);
    }
    let mut data = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(transport)? {
        if data.len() + chunk.len() > limit {
            return Err(Error::Limit);
        }
        data.extend_from_slice(&chunk);
    }
    Ok(data)
}

async fn rejected(response: Response) -> Error {
    let status = response.status().as_u16();
    if matches!(status, 401 | 403 | 404) {
        return Error::Rejected;
    }
    if !response
        .headers()
        .get("content-type")
        .and_then(|media| media.to_str().ok())
        .and_then(|media| media.split(';').next())
        .is_some_and(|media| media.trim().eq_ignore_ascii_case("application/json"))
    {
        return match status {
            // Connect maps bare intermediary errors to unavailable. They are
            // safe to retry only for reads or idempotent submissions.
            429 | 502..=504 => Error::GatewayUnavailable,
            _ => Error::Rejected,
        };
    }
    match body(response, LIMIT).await {
        Ok(data) => match serde_json::from_slice::<Failure>(&data) {
            Ok(Failure {
                code: Code::ResourceExhausted,
            }) if status != 429 => Error::Invalid,
            Ok(Failure { code }) => Error::Wire(code),
            Err(_) => Error::Invalid,
        },
        Err(Error::Limit) => Error::Limit,
        Err(_) => Error::Invalid,
    }
}

enum TokenFailure {
    Request,
    Timeout,
    Transport,
    Status(u16),
    Decode,
    InvalidGrant,
}

impl TokenFailure {
    fn from_http_error(error: Error) -> Self {
        match error {
            Error::Invalid => Self::Request,
            Error::Timeout => Self::Timeout,
            Error::Limit => Self::Decode,
            _ => Self::Transport,
        }
    }
}

struct TokenFetch<'a> {
    service: &'a Service,
    deadline: Instant,
    finished: bool,
}

impl Drop for TokenFetch<'_> {
    fn drop(&mut self) {
        // A caller can drop this fetch when its own budget expires, before
        // reqwest is able to return the token request's timeout.
        if !self.finished && Instant::now() >= self.deadline {
            self.service
                .log_token_failure(TokenFailure::Timeout, Error::Timeout);
        }
    }
}

impl Service {
    pub fn relay(&self, origin: &str, grant: String) -> Call<Self> {
        let origin = if origin.is_empty() {
            &self.base
        } else {
            origin
        };
        let url = endpoint(origin, true).map_err(|_| "Invalid relay origin.")?;
        if grant.is_empty()
            || !(url.as_str() == self.base
                || (self.base == "https://ownsand.api.delino.io/"
                    && url.as_str() == "https://ownsand-relay.api.delino.io/"))
        {
            return Err("Unexpected OwnSand relay.");
        }
        Ok(Self {
            base: format!("{url}delino.ownsand.v1.RelayService/"),
            grant: Some(grant),
            ..self.clone()
        })
    }

    fn log_token_failure(&self, failure: TokenFailure, error: Error) -> Error {
        let (kind, status) = match failure {
            TokenFailure::Request => ("request", None),
            TokenFailure::Timeout => ("timeout", None),
            TokenFailure::Transport => ("transport", None),
            TokenFailure::Status(status) => ("status", Some(status)),
            TokenFailure::Decode => ("decode", None),
            TokenFailure::InvalidGrant => ("invalid_grant", None),
        };
        tracing::warn!(
            resource = self.resource,
            scope = self.scope,
            kind,
            status,
            "logto_machine_token_failed"
        );
        error
    }

    async fn token(&self, deadline: Instant) -> RpcResult<String> {
        let mut cache = self.cache.lock().await;
        let now = Instant::now();
        // The caller can poll this future once more before polling its timer.
        if now >= deadline {
            return Err(Error::DeadlineExpired);
        }
        if let Some((refresh, token)) = &*cache
            && *refresh > now
        {
            return Ok(token.clone());
        }
        let mut fetch = TokenFetch {
            service: self,
            deadline,
            finished: false,
        };
        let result = self.fetch_token(now).await;
        fetch.finished = true;
        let (token, expiry) = result?;
        if let Some(refresh) = expiry.checked_sub(Duration::from_secs(60)) {
            *cache = Some((refresh, token.clone()));
        }
        Ok(token)
    }

    async fn fetch_token(&self, now: Instant) -> RpcResult<(String, Instant)> {
        #[derive(Deserialize)]
        struct Grant {
            access_token: String,
            token_type: String,
            expires_in: u64,
        }
        let http_failure =
            |error| self.log_token_failure(TokenFailure::from_http_error(error), error);
        let invalid_grant = || self.log_token_failure(TokenFailure::InvalidGrant, Error::Invalid);
        let response = self
            .http
            .post(self.token_url.clone())
            .timeout(Duration::from_secs(10))
            .basic_auth(&self.id, Some(&self.secret))
            .form(&[
                ("grant_type", "client_credentials"),
                ("resource", self.resource),
                ("scope", self.scope),
            ])
            .send()
            .await
            .map_err(|error| http_failure(transport(error)))?;
        let status = response.status().as_u16();
        if status != 200 {
            return Err(self.log_token_failure(TokenFailure::Status(status), Error::Rejected));
        }
        let data = body(response, 1 << 20).await.map_err(http_failure)?;
        let grant: Grant = serde_json::from_slice(&data)
            .map_err(|_| self.log_token_failure(TokenFailure::Decode, Error::Invalid))?;
        let expiry = now
            .checked_add(Duration::from_secs(grant.expires_in))
            .ok_or_else(invalid_grant)?;
        if grant.access_token.trim().is_empty()
            || !grant.token_type.eq_ignore_ascii_case("bearer")
            || expiry <= Instant::now()
        {
            return Err(invalid_grant());
        }
        Ok((grant.access_token, expiry))
    }

    async fn send(
        &self,
        owner: &str,
        method: &str,
        data: Vec<u8>,
        stream: bool,
        deadline: Instant,
    ) -> RpcResult<Response> {
        let media = if stream {
            "application/connect+proto"
        } else {
            "application/proto"
        };
        let token = self.token(deadline).await.map_err(|error| {
            if stream && matches!(error, Error::Transport | Error::Timeout) {
                // The stream has not been sent. Keep a grant failure distinct
                // from an interruption after an exec might have been admitted.
                Error::Rejected
            } else {
                error
            }
        })?;
        let mut request = self
            .http
            .post(format!("{}{method}", self.base))
            .bearer_auth(token)
            .header("Connect-Protocol-Version", "1")
            .header("Content-Type", media)
            .body(data);
        if let Some(grant) = &self.grant {
            request = request.header("Ownsand-Relay-Grant-Id", grant);
        }
        if !owner.is_empty() {
            request = request.header("Delino-Acting-User", owner);
        }
        let response = request.send().await.map_err(transport)?;
        if response.status() != 200 {
            return Err(rejected(response).await);
        }
        if !response
            .headers()
            .get("content-type")
            .is_some_and(|s| s == media)
        {
            return Err(Error::Invalid);
        }
        Ok(response)
    }

    async fn call<T: Message + Default>(
        &self,
        deadline: Instant,
        owner: &str,
        method: &str,
        request: impl Message,
    ) -> RpcResult<T> {
        let response = self
            .send(owner, method, request.encode_to_vec(), false, deadline)
            .await?;
        let limit = if method == "ListSessionEvents" {
            TRANSCRIPT_PAGE_LIMIT
        } else {
            LIMIT
        };
        T::decode(body(response, limit).await?.as_slice()).map_err(|_| Error::Invalid)
    }

    pub async fn before<T: Message + Default>(
        &self,
        deadline: Instant,
        owner: &str,
        method: &str,
        request: impl Message,
    ) -> RpcResult<T> {
        // The budget is shared by the calls in an attempt. At expiry leave
        // the in-flight operation's timeout classification to its caller.
        if Instant::now() >= deadline {
            return Err(Error::Timeout);
        }
        match timeout_at(deadline, self.call(deadline, owner, method, request)).await {
            Err(_) | Ok(Err(Error::DeadlineExpired)) => Err(Error::Timeout),
            Ok(result) => result,
        }
    }

    /// Only use this for reads and submissions with a stable idempotency key.
    pub async fn poll<T: Message + Default>(
        &self,
        deadline: Instant,
        owner: &str,
        method: &'static str,
        request: impl Message,
    ) -> AttemptResult<T> {
        self.before(deadline, owner, method, request)
            .await
            .map_err(|error| {
                if retryable_poll(error) {
                    AttemptError::Pending {
                        operation: method,
                        error,
                    }
                } else {
                    AttemptError::Final(error.message())
                }
            })
    }

    pub async fn stream(
        &self,
        deadline: Instant,
        owner: &str,
        method: &str,
        request: impl Message,
    ) -> RpcResult<Stream> {
        let size = request.encoded_len();
        // SandRun rejects larger requests with resource_exhausted before
        // admission. Catch that permanent input error before sending.
        if size > 2 << 20 {
            return Err(Error::Local("SandRun command request exceeded 2 MiB."));
        }
        let mut data = vec![0];
        data.extend_from_slice(&(size as u32).to_be_bytes());
        request.encode(&mut data).map_err(|_| Error::Invalid)?;
        let response = self.send(owner, method, data, true, deadline).await?;
        Ok(Stream {
            response,
            data: BytesMut::new(),
        })
    }
}

pub struct Stream {
    response: Response,
    data: BytesMut,
}

impl Stream {
    async fn fill(&mut self, n: usize) -> RpcResult<()> {
        while self.data.len() < n {
            let chunk = self
                .response
                .chunk()
                .await
                .map_err(transport)?
                .ok_or(Error::Interrupted)?;
            self.data.extend_from_slice(&chunk);
        }
        Ok(())
    }

    pub async fn next<T: Message + Default>(&mut self) -> RpcResult<Option<T>> {
        self.fill(5).await?;
        let flags = self.data.get_u8();
        let size = self.data.get_u32() as usize;
        if size > LIMIT {
            return Err(Error::Limit);
        }
        if !matches!(flags, 0 | 2) {
            return Err(Error::Invalid);
        }
        self.fill(size).await?;
        let frame = self.data.split_to(size);
        match flags {
            0 => T::decode(frame.freeze())
                .map(Some)
                .map_err(|_| Error::Invalid),
            2 => {
                #[derive(Deserialize)]
                struct End {
                    error: Option<Failure>,
                }
                let end: End = serde_json::from_slice(&frame).map_err(|_| Error::Invalid)?;
                end.error
                    .map_or(Ok(None), |failure| Err(Error::Wire(failure.code)))
            }
            _ => Err(Error::Invalid),
        }
    }
}

#[cfg(test)]
#[path = "tests/machine_token.rs"]
mod machine_token_tests;

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_delegate_to_configured_origins() {
        for origin in [
            "http://outside.example",
            "https://x?token=1",
            "https://a@x",
            "https://x/path",
            "",
        ] {
            assert!(endpoint(origin, true).is_err());
        }
        assert!(endpoint("http://127.0.0.1:8090", true).is_ok());
        assert!(endpoint("https://issuer.example/token", false).is_ok());
    }

    #[test]
    fn idempotent_polls_retry_transient_failures() {
        for error in [
            Error::Wire(Code::Unavailable),
            Error::Wire(Code::Aborted),
            Error::Wire(Code::DeadlineExceeded),
            Error::Transport,
            Error::Timeout,
            Error::GatewayUnavailable,
        ] {
            assert!(retryable_poll(error));
        }
        let rejected = Error::Wire(Code::ResourceExhausted);
        assert!(retryable_poll(rejected));
        for error in [Error::Invalid, Error::Limit, Error::Wire(Code::Other)] {
            assert!(!retryable_poll(error));
        }
    }
}

#[cfg(test)]
#[path = "tests/native.rs"]
mod native_tests;
