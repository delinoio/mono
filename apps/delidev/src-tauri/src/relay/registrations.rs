// SPDX-License-Identifier: Apache-2.0

//! The registrations of an endpoint with its service.

use std::time::Instant;

use reqwest::Url;
use serde::{Deserialize, Serialize};
use uuid::Uuid;

use super::{ConnectionNotifications, EventSource, NotificationState, Relay, Snapshot};
use crate::{
    core::Target,
    error::{CommandError, ErrorCode},
    http::Endpoint,
    operation::{Operation, log_result},
    secret::Secret,
    service::ServiceId,
    services::registration::{self, RegisteredResource, RegistrationKind, RegistrationTarget},
    vault::{
        now_ms,
        record::{Contents, KnownBody, NotificationEndpointBody, RecordScope},
    },
};

/// A registration in the vault.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RegistrationRecord {
    pub id: Uuid,
    /// The name that the user confirmed.
    pub name: String,
    pub resource: RegisteredResource,
    /// The address of the service at the time of the registration. The user can
    /// give the connection another server later.
    pub service_url: Url,
    pub created_at_ms: u64,
}

/// A registration in the results of the commands.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Registration {
    pub id: Uuid,
    pub kind: RegistrationKind,
    pub name: String,
    pub created_at_ms: u64,
}

impl From<&RegistrationRecord> for Registration {
    fn from(record: &RegistrationRecord) -> Self {
        Self {
            id: record.id,
            kind: record.resource.kind(),
            name: record.name.clone(),
            created_at_ms: record.created_at_ms,
        }
    }
}

/// A registration that the app could not remove. The user removes it at the
/// service.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RemainingRegistration {
    #[serde(flatten)]
    pub registration: Registration,
    pub failure: CommandError,
}

/// Result of `notifications_delete`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DeletedNotifications {
    pub remaining: Vec<RemainingRegistration>,
}

/// Result of `notification_url_read`, the only result with a secret. The user
/// pastes the URL at the service.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct WebhookUrl {
    pub url: String,
}

/// The URL that receives the webhooks. It contains the endpoint secret.
fn webhook_url(endpoint: &NotificationEndpointBody) -> Result<Url, CommandError> {
    Endpoint::from(&endpoint.relay).path(&["v1", "hooks", endpoint.endpoint_secret.expose()])
}

/// The record ID and the URL of the endpoint that receives webhooks for a
/// connection.
fn webhook_endpoint(
    contents: &Contents,
    snapshot: &Snapshot,
    connection_id: Uuid,
) -> Result<(Uuid, Secret), CommandError> {
    let endpoint = snapshot
        .of_connection(connection_id)
        .next()
        .ok_or(ErrorCode::NotificationsNotFound)?;
    let is_usable = endpoint.event_source == EventSource::Webhook
        && !matches!(
            snapshot.state(endpoint),
            NotificationState::Missing | NotificationState::OtherRelay
        );
    if !is_usable {
        return Err(ErrorCode::NotificationsExist.into());
    }
    let record_id = contents
        .endpoints()
        .into_iter()
        .find(|(_, other)| other.endpoint_id == endpoint.endpoint_id)
        .map(|(id, _)| id)
        .ok_or(ErrorCode::NotificationsNotFound)?;
    Ok((record_id, Secret::new(webhook_url(endpoint)?)))
}

/// Changes the registrations of an endpoint that still exists.
fn change_registrations(
    contents: &mut Contents,
    record_id: Uuid,
    change: impl FnOnce(&mut Vec<RegistrationRecord>),
) -> Result<(), CommandError> {
    let mut body = contents
        .endpoints()
        .into_iter()
        .find(|(id, _)| *id == record_id)
        .map(|(_, body)| body.clone())
        .ok_or(ErrorCode::NotificationsNotFound)?;
    change(&mut body.registrations);
    contents.put(
        record_id,
        RecordScope::Synced,
        KnownBody::NotificationEndpoint(Box::new(body)),
        now_ms(),
    );
    Ok(())
}

impl Relay {
    /// Returns the URL for a user who registers it without the app.
    pub async fn url(&self, connection_id: Uuid) -> Result<WebhookUrl, CommandError> {
        let work = self.read(move |contents, default| {
            super::find_connection(contents, connection_id)?;
            let snapshot = Snapshot::new(contents, default);
            let (_, url) = webhook_endpoint(contents, &snapshot, connection_id)?;
            Ok(WebhookUrl {
                url: url.expose().to_owned(),
            })
        });
        self.logged(Operation::NotificationUrlRead, Some(connection_id), work)
            .await
    }

    /// Registers the endpoint of a connection with its service. The user
    /// confirmed `name`.
    pub async fn register(
        &self,
        connection_id: Uuid,
        target: RegistrationTarget,
        name: String,
    ) -> Result<ConnectionNotifications, CommandError> {
        let _one_at_a_time = self.0.registrations.lock().await;
        let (record_id, url) = self
            .read(move |contents, default| {
                super::find_connection(contents, connection_id)?;
                let snapshot = Snapshot::new(contents, default);
                webhook_endpoint(contents, &snapshot, connection_id)
            })
            .await?;

        let created = {
            let (name, url) = (name.clone(), url.clone());
            self.0
                .core
                .change(
                    service(Operation::NotificationRegister, connection_id),
                    |session| async {
                        let created =
                            registration::create(session.clone(), target, name, url).await?;
                        Ok((session, created))
                    },
                )
                .await
        };
        let (session, resource) = match created {
            Ok(created) => created,
            Err(error) if error.code == ErrorCode::RegistrationUnavailable => {
                return self.use_checks(connection_id).await;
            }
            Err(error) => return Err(error),
        };

        let record = RegistrationRecord {
            id: Uuid::now_v7(),
            name,
            resource: resource.clone(),
            service_url: session.endpoint.url.clone(),
            created_at_ms: now_ms(),
        };
        let stored = self
            .update(move |contents, default| {
                change_registrations(contents, record_id, |registrations| {
                    registrations.push(record);
                })?;
                super::view_of(contents, default, connection_id)
            })
            .await;
        if stored.is_err() {
            // Without the record, the app could never remove the registration.
            // The connection can be deleted by now, so use its old session.
            let started = Instant::now();
            let service_id = session.service_id;
            let removed = registration::remove(session, resource, url).await;
            log_result(
                Operation::NotificationUnregister,
                Some(service_id),
                Some(connection_id),
                started,
                &removed,
            );
        }
        stored
    }

    /// Changes a `supabase` connection to check requests, because Supabase
    /// gives webhooks only to some organizations. Another service has no such
    /// way, and neither has a connection that already uses webhooks in another
    /// project.
    async fn use_checks(
        &self,
        connection_id: Uuid,
    ) -> Result<ConnectionNotifications, CommandError> {
        let name = self
            .read(move |contents, default| {
                let connection = super::find_connection(contents, connection_id)?;
                let has_registrations = Snapshot::new(contents, default)
                    .of_connection(connection_id)
                    .any(|endpoint| !endpoint.registrations.is_empty());
                if connection.service_id != ServiceId::Supabase || has_registrations {
                    return Err(ErrorCode::RegistrationUnavailable.into());
                }
                Ok(connection.display_name.clone())
            })
            .await?;
        self.delete_all(connection_id, name).await?;
        self.enable(connection_id, EventSource::CheckRequest).await
    }

    /// Removes one registration at the service. The user confirmed `name`.
    pub async fn unregister(
        &self,
        connection_id: Uuid,
        registration_id: Uuid,
        name: String,
    ) -> Result<ConnectionNotifications, CommandError> {
        let _one_at_a_time = self.0.registrations.lock().await;
        let (record_id, record, url) = self
            .read(move |contents, _| {
                super::find_connection(contents, connection_id)?;
                contents
                    .endpoints()
                    .into_iter()
                    .filter(|(_, endpoint)| endpoint.connection_id == connection_id)
                    .find_map(|(record_id, endpoint)| {
                        let record = endpoint
                            .registrations
                            .iter()
                            .find(|record| record.id == registration_id)?;
                        Some((record_id, record.clone(), webhook_url(endpoint)))
                    })
                    .ok_or_else(|| ErrorCode::RegistrationNotFound.into())
            })
            .await?;
        if record.name != name {
            return Err(ErrorCode::ResourceChanged.into());
        }
        self.remove_at_service(connection_id, record, Secret::new(url?))
            .await?;
        self.update(move |contents, default| {
            change_registrations(contents, record_id, |registrations| {
                registrations.retain(|record| record.id != registration_id);
            })?;
            super::view_of(contents, default, connection_id)
        })
        .await
    }

    /// Removes every registration of a connection. Returns those that remain.
    pub(super) async fn unregister_all(
        &self,
        connection_id: Uuid,
    ) -> Result<Vec<RemainingRegistration>, CommandError> {
        let registrations = self
            .read(move |contents, _| {
                Ok(contents
                    .endpoints()
                    .into_iter()
                    .filter(|(_, endpoint)| endpoint.connection_id == connection_id)
                    .flat_map(|(_, endpoint)| {
                        endpoint
                            .registrations
                            .iter()
                            .map(|record| (record.clone(), webhook_url(endpoint)))
                            .collect::<Vec<_>>()
                    })
                    .collect::<Vec<_>>())
            })
            .await?;
        let mut remaining = Vec::new();
        for (record, url) in registrations {
            let registration = Registration::from(&record);
            let removed = match url {
                Ok(url) => {
                    self.remove_at_service(connection_id, record, Secret::new(url))
                        .await
                }
                Err(error) => Err(error),
            };
            if let Err(failure) = removed {
                remaining.push(RemainingRegistration {
                    registration,
                    failure,
                });
            }
        }
        Ok(remaining)
    }

    async fn remove_at_service(
        &self,
        connection_id: Uuid,
        record: RegistrationRecord,
        url: Secret,
    ) -> Result<(), CommandError> {
        self.0
            .core
            .change(
                service(Operation::NotificationUnregister, connection_id),
                |session| async {
                    // Another server does not have the registration, and a
                    // missing one would look like a success.
                    if session.endpoint.url != record.service_url {
                        return Err(ErrorCode::ResourceChanged.into());
                    }
                    registration::remove(session, record.resource, url).await
                },
            )
            .await
    }
}

const fn service(operation: Operation, connection_id: Uuid) -> Target {
    Target {
        operation,
        connection_id,
        services: registration::SERVICES,
    }
}
