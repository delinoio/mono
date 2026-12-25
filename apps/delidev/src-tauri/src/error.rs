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
    /// The command does not support the service of the connection.
    WrongService,
    /// This device has no credential for the connection.
    CredentialMissing,
    /// This build has no sign-in with the requested service, method or access.
    SignInUnavailable,
    /// The sign-in ended, or another command already waits for it.
    SignInNotFound,
    /// The user or the service refused the access.
    SignInDenied,
    /// The user did not finish the sign-in in time.
    SignInExpired,
    /// The app or a new sign-in ended this one.
    SignInCanceled,
    /// The service rejected the sign-in, or the app cannot receive its answer.
    SignInFailed,
    /// The operating system did not open a browser.
    BrowserUnavailable,
    /// The service rejected the credential (HTTP 401), or the sign-in ended.
    CredentialExpired,
    /// The credential does not give this access (HTTP 403).
    PermissionDenied,
    /// The service has no such resource, or hides it (HTTP 404).
    ResourceNotFound,
    /// The resource does not have the name that the user confirmed.
    ResourceChanged,
    /// Too many requests (HTTP 429). `retry_after_ms` can say when to retry.
    RateLimited,
    /// The service rejected the content of the request (another HTTP 4xx).
    RequestRejected,
    /// The service failed (HTTP 5xx).
    ServiceFailed,
    /// No connection to the server.
    Unreachable,
    /// The server has no trusted certificate, or it does not use TLS.
    TlsFailed,
    /// The server did not finish its response in time.
    TimedOut,
    /// The server sent a redirect that would give the credential to another
    /// server.
    RedirectRefused,
    ResponseTooLarge,
    /// The response does not have the documented format.
    UnreadableResponse,
    /// No connection to the relay, or the relay is stopping.
    RelayUnreachable,
    /// The relay has a limit that this device reached.
    RelayLimited,
    /// The relay rejected the request, or its answer has another format.
    RelayFailed,
    /// The connection already has notifications that do not fit the request.
    NotificationsExist,
    /// The connection has no notifications.
    NotificationsNotFound,
    /// The service does not offer the registration for this resource. The user
    /// can add the endpoint URL without the app.
    RegistrationUnavailable,
    /// The connection has no registration with the ID.
    RegistrationNotFound,
    /// Something that the user made at the service uses the resource.
    ResourceInUse,
    /// Settings sync is off on this device, or it has no passphrase yet.
    SyncNotSetUp,
    /// Google Drive already has a copy of the vault.
    SyncCopyExists,
    /// Google Drive has no copy of the vault any more.
    SyncCopyMissing,
    /// The key of this device does not open the copy. Another device created a
    /// new one, or the copy is damaged.
    SyncCopyUnreadable,
    SyncCopyTooLarge,
    /// A newer app version wrote the copy.
    SyncUnsupportedVersion,
    SyncPassphraseWrong,
    /// Other devices changed the copy during every attempt.
    SyncConflict,
    /// A defect in the app.
    Internal,
}

impl ErrorCode {
    /// Whether the service or the network caused the failure. The last
    /// successful data is still useful then.
    pub const fn is_connection_failure(self) -> bool {
        matches!(
            self,
            Self::CredentialMissing
                | Self::CredentialExpired
                | Self::PermissionDenied
                | Self::ResourceNotFound
                | Self::RateLimited
                | Self::RequestRejected
                | Self::ServiceFailed
                | Self::Unreachable
                | Self::TlsFailed
                | Self::TimedOut
                | Self::RedirectRefused
                | Self::ResponseTooLarge
                | Self::UnreadableResponse
        )
    }
}

/// Arguments that `ErrorCode::InvalidArgument` can name.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum Field {
    DisplayName,
    Server,
    Credential,
    /// An ID that names a resource of the service.
    Resource,
    Query,
    Matchers,
    Duration,
    Comment,
    Record,
    Urls,
    CompletedText,
    EventSource,
    AlertTypes,
    Passphrase,
    /// The translated texts of the notifications.
    Texts,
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
            serde_json::to_value(CommandError::from(ErrorCode::VaultDamaged)).unwrap(),
            serde_json::json!({ "code": "vault-damaged" })
        );
        assert_eq!(
            serde_json::to_value(CommandError::invalid(Field::DisplayName)).unwrap(),
            serde_json::json!({ "code": "invalid-argument", "field": "displayName" })
        );
    }
}
