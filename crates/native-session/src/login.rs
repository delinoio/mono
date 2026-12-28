// SPDX-License-Identifier: Apache-2.0
//! Native Logto authorization. The webview never handles the callback or PKCE
//! verifier.

use std::time::Duration;

use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use sha2::{Digest, Sha256};
use tokio::sync::watch;
use url::Url;
use uuid::Uuid;

use crate::Secret;

#[cfg(not(any(target_os = "android", target_os = "ios")))]
mod loopback;

#[derive(Debug, PartialEq, Eq)]
pub enum Error {
    Failed,
    Browser,
    Denied,
    Canceled,
    Expired,
}

pub struct Login {
    current: watch::Sender<Option<Uuid>>,
    #[cfg(any(target_os = "android", target_os = "ios"))]
    urls: tokio::sync::broadcast::Sender<Url>,
}

impl Default for Login {
    fn default() -> Self {
        Self {
            current: watch::Sender::new(None),
            #[cfg(any(target_os = "android", target_os = "ios"))]
            urls: tokio::sync::broadcast::channel(8).0,
        }
    }
}

pub struct Client<'a> {
    pub tenant: &'a Url,
    pub client_id: &'a str,
    pub mobile_redirect: &'static str,
    pub scope: &'static str,
    pub resources: &'static [&'static str],
}

pub struct Authorization {
    id: Uuid,
    redirect: String,
    code: Secret,
    verifier: Secret,
}

impl Authorization {
    pub fn fields<'a>(&'a self, client: &'a Client<'_>) -> [(&'static str, &'a str); 5] {
        [
            ("grant_type", "authorization_code"),
            ("client_id", client.client_id),
            ("redirect_uri", &self.redirect),
            ("code", &self.code),
            ("code_verifier", &self.verifier),
        ]
    }
}

fn random() -> Result<String, Error> {
    let mut bytes = [0; 32];
    getrandom::fill(&mut bytes).map_err(|_| Error::Failed)?;
    Ok(URL_SAFE_NO_PAD.encode(bytes))
}

impl Client<'_> {
    fn url(&self, redirect: &str, state: &str, verifier: &str) -> Result<Url, Error> {
        let mut url = self.tenant.join("/oidc/auth").map_err(|_| Error::Failed)?;
        let challenge = URL_SAFE_NO_PAD.encode(Sha256::digest(verifier));
        url.query_pairs_mut()
            .append_pair("response_type", "code")
            .append_pair("client_id", self.client_id)
            .append_pair("redirect_uri", redirect)
            .append_pair("prompt", "consent")
            .append_pair("scope", self.scope)
            .append_pair("state", state)
            .append_pair("code_challenge_method", "S256")
            .append_pair("code_challenge", &challenge)
            .extend_pairs(self.resources.iter().map(|resource| ("resource", resource)));
        Ok(url)
    }
}

// Ignore unrelated links, stale attempts and ambiguous responses.
fn callback(url: &Url, redirect: &str, state: &str) -> Option<Result<Secret, Error>> {
    if url.fragment().is_some() || url.as_str().split_once('?')?.0 != redirect {
        return None;
    }
    let mut received = None;
    let mut result = None;
    for (key, value) in url.query_pairs() {
        match key.as_ref() {
            "state" if received.is_none() => received = Some(value),
            "code" if result.is_none() && !value.is_empty() => {
                result = Some(Ok(Secret::new(value.into_owned())));
            }
            "error" if result.is_none() => {
                result = Some(Err(match value.as_ref() {
                    "access_denied" => Error::Denied,
                    _ => Error::Failed,
                }));
            }
            "code" | "error" | "state" => return None,
            _ => {}
        }
    }
    (received.as_deref() == Some(state))
        .then_some(result)
        .flatten()
}

impl Login {
    pub fn cancel(&self) {
        self.current.send_replace(None);
    }

    #[cfg(any(target_os = "android", target_os = "ios"))]
    pub fn opened(&self, url: Url) {
        let _ = self.urls.send(url);
    }

    pub async fn authorize(
        &self,
        client: &Client<'_>,
        open: impl FnOnce(Url) -> Result<(), Error>,
    ) -> Result<Authorization, Error> {
        let id = Uuid::now_v7();
        let mut current = self.current.subscribe();
        self.current.send_replace(Some(id));
        let verifier = Secret::new(random()?);
        let state = random()?;
        #[cfg(not(any(target_os = "android", target_os = "ios")))]
        let (listener, redirect) = loopback::bind().await?;
        #[cfg(any(target_os = "android", target_os = "ios"))]
        let (mut urls, redirect) = (self.urls.subscribe(), client.mobile_redirect.to_owned());
        let url = client.url(&redirect, &state, &verifier)?;
        if *current.borrow() != Some(id) {
            return Err(Error::Canceled);
        }
        open(url)?;
        let receive = async {
            #[cfg(not(any(target_os = "android", target_os = "ios")))]
            return loopback::receive(listener, &redirect, &state).await;
            #[cfg(any(target_os = "android", target_os = "ios"))]
            loop {
                let url = urls.recv().await.map_err(|_| Error::Failed)?;
                if let Some(result) = callback(&url, &redirect, &state) {
                    return result;
                }
            }
        };
        let code = tokio::select! {
            biased;
            _ = current.wait_for(|active| *active != Some(id)) => return Err(Error::Canceled),
            result = tokio::time::timeout(Duration::from_secs(600), receive) => result.map_err(|_| Error::Expired)??,
        };
        Ok(Authorization {
            id,
            redirect,
            code,
            verifier,
        })
    }

    /// Call with the session lock held so sign-out cannot race installation
    /// of a grant that was in flight when the user canceled.
    pub fn finish(&self, authorization: Authorization) -> Result<Uuid, Error> {
        let id = authorization.id;
        if self.current.send_if_modified(|current| {
            if *current != Some(id) {
                return false;
            }
            *current = None;
            true
        }) {
            Ok(id)
        } else {
            Err(Error::Canceled)
        }
    }
}

#[cfg(test)]
mod tests;
