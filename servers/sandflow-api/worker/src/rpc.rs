// SPDX-License-Identifier: FSL-1.1-ALv2

//! Connect protobuf clients. Only fixed diagnostics cross the RPC boundary.
use std::{
    net::IpAddr,
    time::{Duration, Instant},
};

use bytes::{Buf, BytesMut};
use prost::Message;
use reqwest::{Client, Response, Url};
use serde::Deserialize;
use tokio::sync::Mutex;

use crate::{Result, accounts, setting};

const LIMIT: usize = 8 << 20;
pub type Call<T> = std::result::Result<T, &'static str>;
const FAILED: &str = "Execution service request failed.";
const INVALID: &str = "Invalid execution service response.";
pub const EXISTS: &str = "Command already admitted.";
pub const INTERRUPTED: &str = "Execution stream interrupted.";

pub struct Clients {
    pub directory: Option<Service>,
    billing: Option<Service>,
    pub crew: Service,
    pub run: Service,
}
pub struct Service {
    http: Client,
    base: String,
    resource: &'static str,
    scope: &'static str,
    token_url: Url,
    id: String,
    secret: String,
    cache: Mutex<Option<(Instant, String)>>,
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
        let make = |env: &str,
                    resource: &'static str,
                    scope: &'static str,
                    service: &str|
         -> Result<Service> {
            let origin = endpoint(&setting(env, resource), true)?;
            let token_url = endpoint(&setting("LOGTO_TOKEN_ENDPOINT", ""), false)?;
            let id = setting("LOGTO_M2M_CLIENT_ID", "");
            let secret = std::env::var("LOGTO_M2M_CLIENT_SECRET")?;
            if id.is_empty() || secret.is_empty() {
                return Err("missing machine identity".into());
            }
            Ok(Service {
                http: http.clone(),
                base: format!("{origin}{service}/"),
                resource,
                scope,
                token_url,
                id,
                secret,
                cache: Mutex::new(None),
            })
        };
        Ok(Self {
            directory: if setting("ACCOUNTS_API_URL", "").is_empty() {
                None
            } else {
                Some(make(
                    "ACCOUNTS_API_URL",
                    "https://accounts.api.delino.io",
                    "accounts:product-access",
                    "delino.accounts.v1.ProductAccessService",
                )?)
            },
            billing: if setting("ACCOUNTS_API_URL", "").is_empty() {
                None
            } else {
                Some(make(
                    "ACCOUNTS_API_URL",
                    "https://accounts.api.delino.io",
                    "accounts:report-usage",
                    "delino.accounts.v1.UsageService",
                )?)
            },
            crew: make(
                "SANDCREW_API_URL",
                "https://sandcrew.api.delino.io",
                "sandcrew:act-for-user",
                "delino.sandcrew.v1.SessionService",
            )?,
            run: make(
                "SANDRUN_API_URL",
                "https://sandrun.api.delino.io",
                "sandrun:act-for-user",
                "delino.sandrun.v1.DevSessionService",
            )?,
        })
    }

    pub async fn authorize(
        &self,
        user: &str,
        organization: &str,
        membership: Option<uuid::Uuid>,
    ) -> Call<()> {
        let (directory, member) = match (&self.directory, membership) {
            (None, None) => return Ok(()),
            (Some(directory), Some(member)) => (directory, member),
            _ => return Err(INVALID),
        };
        let request = accounts::CheckProductAccessRequest {
            user_id: user.into(),
            organization_id: organization.into(),
            product: accounts::Product::Sandflow.into(),
            delegating_client_id: String::new(),
        };
        let grant: accounts::CheckProductAccessResponse = tokio::time::timeout(
            Duration::from_secs(8),
            directory.call("", "CheckProductAccess", request),
        )
        .await
        .map_err(|_| FAILED)??;
        if grant.membership_id != member.to_string()
            || !matches!(
                grant.role(),
                accounts::ProductRole::Admin | accounts::ProductRole::Member
            )
        {
            return Err(FAILED);
        }
        let billing = self.billing.as_ref().ok_or(FAILED)?;
        let service = accounts::ServiceId::Sandflow as i32;
        let account: accounts::GetOrganizationBillingResponse = tokio::time::timeout(
            Duration::from_secs(8),
            billing.call(
                "",
                "GetOrganizationBilling",
                accounts::GetOrganizationBillingRequest {
                    service,
                    organization_id: organization.into(),
                },
            ),
        )
        .await
        .map_err(|_| FAILED)??;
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

async fn body(mut response: Response, limit: usize) -> Call<Vec<u8>> {
    let mut data = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(|_| FAILED)? {
        if data.len() + chunk.len() > limit {
            return Err(INVALID);
        }
        data.extend_from_slice(&chunk);
    }
    Ok(data)
}

impl Service {
    async fn token(&self) -> Call<String> {
        #[derive(Deserialize)]
        struct Grant {
            access_token: String,
            token_type: String,
            expires_in: u64,
        }
        let mut cache = self.cache.lock().await;
        let now = Instant::now();
        if let Some((refresh, token)) = &*cache
            && *refresh > now
        {
            return Ok(token.clone());
        }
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
            .map_err(|_| FAILED)?;
        if response.status() != 200 {
            return Err(FAILED);
        }
        let grant: Grant =
            serde_json::from_slice(&body(response, 1 << 20).await?).map_err(|_| FAILED)?;
        let expiry = now
            .checked_add(Duration::from_secs(grant.expires_in))
            .ok_or(FAILED)?;
        if grant.access_token.trim().is_empty()
            || !grant.token_type.eq_ignore_ascii_case("bearer")
            || expiry <= Instant::now()
        {
            return Err(FAILED);
        }
        if let Some(refresh) = expiry.checked_sub(Duration::from_secs(60)) {
            *cache = Some((refresh, grant.access_token.clone()));
        }
        Ok(grant.access_token)
    }

    async fn send(&self, owner: &str, method: &str, data: Vec<u8>, stream: bool) -> Call<Response> {
        let media = if stream {
            "application/connect+proto"
        } else {
            "application/proto"
        };
        let mut request = self
            .http
            .post(format!("{}{method}", self.base))
            .bearer_auth(self.token().await?)
            .header("Connect-Protocol-Version", "1")
            .header("Content-Type", media)
            .body(data);
        if !owner.is_empty() {
            request = request.header("Delino-Acting-User", owner);
        }
        let response = request
            .send()
            .await
            .map_err(|_| if stream { INTERRUPTED } else { FAILED })?;
        if response.status() != 200 {
            return Err(FAILED);
        }
        if !response
            .headers()
            .get("content-type")
            .is_some_and(|s| s == media)
        {
            return Err(INVALID);
        }
        Ok(response)
    }

    pub async fn call<T: Message + Default>(
        &self,
        owner: &str,
        method: &str,
        request: impl Message,
    ) -> Call<T> {
        let response = self
            .send(owner, method, request.encode_to_vec(), false)
            .await?;
        T::decode(body(response, LIMIT).await?.as_slice()).map_err(|_| INVALID)
    }

    pub async fn stream(&self, owner: &str, method: &str, request: impl Message) -> Call<Stream> {
        let mut data = vec![0];
        data.extend_from_slice(&(request.encoded_len() as u32).to_be_bytes());
        request.encode(&mut data).map_err(|_| INVALID)?;
        let response = self.send(owner, method, data, true).await?;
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
    async fn fill(&mut self, n: usize) -> Call<()> {
        while self.data.len() < n {
            let chunk = self
                .response
                .chunk()
                .await
                .map_err(|_| INTERRUPTED)?
                .ok_or(INTERRUPTED)?;
            self.data.extend_from_slice(&chunk);
        }
        Ok(())
    }

    pub async fn next<T: Message + Default>(&mut self) -> Call<Option<T>> {
        self.fill(5).await?;
        let flags = self.data.get_u8();
        let size = self.data.get_u32() as usize;
        if size > LIMIT {
            return Err(INVALID);
        }
        self.fill(size).await?;
        let frame = self.data.split_to(size);
        match flags {
            0 => T::decode(frame.freeze()).map(Some).map_err(|_| INVALID),
            2 => {
                #[derive(Deserialize)]
                struct End {
                    error: Option<Failure>,
                }
                #[derive(Deserialize)]
                struct Failure {
                    code: String,
                }
                let end: End = serde_json::from_slice(&frame).map_err(|_| INVALID)?;
                match end.error.as_ref().map(|e| e.code.as_str()) {
                    None => Ok(None),
                    Some("already_exists") => Err(EXISTS),
                    Some("unavailable" | "deadline_exceeded") => Err(INTERRUPTED),
                    _ => Err(FAILED),
                }
            }
            _ => Err(INVALID),
        }
    }
}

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
}
