// SPDX-License-Identifier: Apache-2.0

//! Sign-ins that the user finishes in the browser.

use std::sync::{Arc, Mutex, MutexGuard, PoisonError};

use serde::{Deserialize, Serialize};
use tokio::sync::Notify;
use url::Url;
use uuid::Uuid;

use crate::{
    connections::SignInConnection,
    error::{CommandError, ErrorCode, Field},
    oauth::{Access, Flow, Permissions},
    service::{ServiceId, SignInMethod},
};

const MAX_COMPLETED_TEXT_CHARS: usize = 200;

/// Arguments of `sign_in_start`.
#[derive(Debug, Clone, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SignInInput {
    #[serde(flatten)]
    pub connection: SignInConnection,
    pub access: Access,
    /// Also ask for the access that registers notifications.
    #[serde(default)]
    pub notifications: bool,
}

impl SignInInput {
    pub const fn permissions(&self) -> Permissions {
        Permissions {
            access: self.access,
            notifications: self.notifications,
        }
    }
}

/// Result of `sign_in_start`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SignIn {
    pub id: Uuid,
    pub method: SignInMethod,
    /// The code that the user compares or enters on the page of the service.
    pub user_code: Option<String>,
    pub expires_at_ms: u64,
}

/// What the app does with the tokens of a sign-in.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Purpose {
    Connection {
        service_id: ServiceId,
        connection: SignInConnection,
    },
    SettingsSync,
}

impl Purpose {
    pub const fn service_id(&self) -> Option<ServiceId> {
        match self {
            Self::Connection { service_id, .. } => Some(*service_id),
            Self::SettingsSync => None,
        }
    }
}

struct Pending {
    id: Uuid,
    purpose: Purpose,
    page: Url,
    /// `None` while a command waits for the user.
    flow: Option<Flow>,
    canceled: Arc<Notify>,
}

/// A sign-in that a command waits for.
pub struct Waiting {
    pub purpose: Purpose,
    pub flow: Flow,
    pub canceled: Arc<Notify>,
}

/// The current sign-in. A new one replaces it, because a user finishes one at a
/// time and the loopback ports are limited.
#[derive(Default)]
pub struct SignIns {
    current: Mutex<Option<Pending>>,
}

impl SignIns {
    fn lock(&self) -> MutexGuard<'_, Option<Pending>> {
        self.current.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Ends the current sign-in and frees its loopback port.
    pub fn cancel_current(&self) {
        if let Some(pending) = self.lock().take() {
            pending.canceled.notify_one();
        }
    }

    pub fn insert(&self, purpose: Purpose, method: SignInMethod, flow: Flow) -> SignIn {
        let sign_in = SignIn {
            id: Uuid::now_v7(),
            method,
            user_code: flow.user_code.clone(),
            expires_at_ms: flow.expires_at_ms,
        };
        let previous = self.lock().replace(Pending {
            id: sign_in.id,
            purpose,
            page: flow.page.clone(),
            flow: Some(flow),
            canceled: Arc::new(Notify::new()),
        });
        if let Some(previous) = previous {
            previous.canceled.notify_one();
        }
        sign_in
    }

    fn find<T>(
        &self,
        id: Uuid,
        select: impl FnOnce(&mut Pending) -> Option<T>,
    ) -> Result<T, CommandError> {
        self.lock()
            .as_mut()
            .filter(|pending| pending.id == id)
            .and_then(select)
            .ok_or_else(|| ErrorCode::SignInNotFound.into())
    }

    pub fn page(&self, id: Uuid) -> Result<Url, CommandError> {
        self.find(id, |pending| Some(pending.page.clone()))
    }

    /// Takes the sign-in to wait for it. Only one command can wait, and only
    /// the command for the purpose of the sign-in.
    pub fn wait(
        &self,
        id: Uuid,
        is_expected: impl FnOnce(&Purpose) -> bool,
    ) -> Result<Waiting, CommandError> {
        self.find(id, |pending| {
            if !is_expected(&pending.purpose) {
                return None;
            }
            Some(Waiting {
                flow: pending.flow.take()?,
                purpose: pending.purpose.clone(),
                canceled: pending.canceled.clone(),
            })
        })
    }

    /// Ends a sign-in. An unknown ID is not an error, because the sign-in can
    /// end at the same time.
    pub fn cancel(&self, id: Uuid) {
        let mut current = self.lock();
        if current.as_ref().is_some_and(|pending| pending.id == id)
            && let Some(pending) = current.take()
        {
            pending.canceled.notify_one();
        }
    }
}

#[cfg(test)]
impl SignIns {
    /// Whether a command waits for the sign-in.
    pub fn is_waiting(&self, id: Uuid) -> bool {
        self.lock()
            .as_ref()
            .is_some_and(|pending| pending.id == id && pending.flow.is_none())
    }
}

/// Checks the text that the browser shows after a sign-in.
pub fn validate_completed_text(text: &str) -> Result<(), CommandError> {
    if text.chars().count() > MAX_COMPLETED_TEXT_CHARS {
        return Err(CommandError::invalid(Field::CompletedText));
    }
    Ok(())
}
