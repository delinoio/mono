// SPDX-License-Identifier: Apache-2.0

//! The error that every service connection command returns.

use serde::Serialize;

/// Stable failure classes. The frontend selects its text from this value, and
/// logs contain nothing else about a failure.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum ErrorCode {
    /// An argument is missing or not valid. `field` names it.
    InvalidArgument,
    /// The server URL uses HTTP and the user has not accepted the warning.
    InsecureHttpNotAccepted,
    /// A new server address needs a new credential in the same request.
    CredentialRequired,
    /// No connection has the given ID.
    ConnectionNotFound,
    /// The vault file cannot be decrypted or parsed.
    VaultDamaged,
    /// A vault file exists, but secure storage has no key for it.
    VaultKeyMissing,
    /// A newer app version wrote the vault file.
    VaultUnsupportedVersion,
    /// The vault is readable, so there is nothing to reset.
    VaultNotDamaged,
    /// The secure storage of the operating system failed or is locked.
    SecureStorageUnavailable,
    /// Reading or writing a local file failed.
    StorageFailed,
    /// A defect in the app.
    Internal,
}

/// Arguments that `ErrorCode::InvalidArgument` can name.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum Field {
    DisplayName,
    Server,
    Credential,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, thiserror::Error)]
#[error("{code:?}")]
#[serde(rename_all = "camelCase")]
pub struct CommandError {
    pub code: ErrorCode,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub field: Option<Field>,
}

impl CommandError {
    pub const fn invalid(field: Field) -> Self {
        Self {
            code: ErrorCode::InvalidArgument,
            field: Some(field),
        }
    }
}

impl From<ErrorCode> for CommandError {
    fn from(code: ErrorCode) -> Self {
        Self { code, field: None }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn serializes_code_and_optional_field() {
        assert_eq!(
            serde_json::to_value(CommandError::from(ErrorCode::VaultDamaged)).unwrap(),
            serde_json::json!({ "code": "vault-damaged" })
        );
        assert_eq!(
            serde_json::to_value(CommandError::invalid(Field::DisplayName)).unwrap(),
            serde_json::json!({ "code": "invalid-argument", "field": "displayName" })
        );
    }
}
