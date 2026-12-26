// SPDX-License-Identifier: Apache-2.0

use serde::Serialize;

/// Stable failure classes. The frontend selects its text from this value, and
/// logs contain nothing else about a failure.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum ErrorCode {
    BrowserUnavailable,
    CredentialExpired,
    InsecureHttpNotAccepted,
    Internal,
    InvalidArgument,
    PermissionDenied,
    RateLimited,
    RedirectRefused,
    RequestRejected,
    ResourceNotFound,
    ResponseTooLarge,
    ServiceFailed,
    SignInCanceled,
    SignInDenied,
    SignInExpired,
    SignInFailed,
    SignInUnavailable,
    StorageFailed,
    TimedOut,
    TlsFailed,
    Unreachable,
    UnreadableResponse,
}
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum Field {
    Resource,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, thiserror::Error)]
#[error("{code:?}")]
#[serde(rename_all = "camelCase")]
pub struct CommandError {
    pub code: ErrorCode,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub field: Option<Field>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub retry_after_ms: Option<u64>,
}

impl CommandError {
    pub const fn invalid(field: Field) -> Self {
        Self {
            code: ErrorCode::InvalidArgument,
            field: Some(field),
            retry_after_ms: None,
        }
    }
}

impl From<ErrorCode> for CommandError {
    fn from(code: ErrorCode) -> Self {
        Self {
            code,
            field: None,
            retry_after_ms: None,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn serializes_code_and_optional_field() {
        assert_eq!(
            serde_json::to_value(CommandError::from(ErrorCode::StorageFailed)).unwrap(),
            serde_json::json!({ "code": "storage-failed" })
        );
        assert_eq!(
            serde_json::to_value(CommandError::invalid(Field::Resource)).unwrap(),
            serde_json::json!({ "code": "invalid-argument", "field": "resource" })
        );
    }
}
