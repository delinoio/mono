// SPDX-License-Identifier: Apache-2.0

//! Registers the endpoint URL of the relay with a service, and removes such a
//! registration again.
//!
//! - <https://docs.sentry.io/api/projects/register-a-new-service-hook/>
//! - <https://app.glitchtip.com/api/docs>
//! - <https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/alert-notifications/>
//! - <https://developers.cloudflare.com/api/resources/alerting/>
//! - <https://posthog.com/docs/alerts>
//! - <https://supabase.com/docs/guides/platform/webhooks>
//!
//! The endpoint URL contains a secret, so no error and no log event contains
//! it.

use std::collections::BTreeMap;

use reqwest::{Method, StatusCode};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use uuid::Uuid;

use super::{cloudflare, issues, posthog, supabase};
use crate::{
    core::Session,
    error::{CommandError, ErrorCode, Field},
    http::check_status,
    secret::Secret,
    service::ServiceId,
};

/// Services with an API for the registration. Firebase sends its alerts only to
/// a function that the user deploys, and Search Console sends none.
pub const SERVICES: &[ServiceId] = &[
    ServiceId::Sentry,
    ServiceId::Glitchtip,
    ServiceId::Grafana,
    ServiceId::Cloudflare,
    ServiceId::Posthog,
    ServiceId::Supabase,
];

/// The name of the resources that the app creates.
const NAME: &str = "DeliDev";
const MAX_ALERT_TYPES: usize = 50;
const MAX_NAME_CHARS: usize = 100;

const GRAFANA_API: &str = "notifications.alerting.grafana.app/v1beta1";

/// Events of a Supabase project that change what the user can expect from it.
/// Backups, preview branches and restarts are not part of the list.
const SUPABASE_EVENTS: [&str; 6] = [
    "v1.project.paused",
    "v1.project.restored",
    "v1.project.removed",
    "v1.project.transferred",
    "v1.project.status.changed",
    "v1.project.secrets.leaked",
];

/// Where the service should send its alerts from.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(
    tag = "type",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase"
)]
pub enum RegistrationTarget {
    /// A project of Sentry or GlitchTip. Both values are slugs.
    IssueProject {
        organization: String,
        project: String,
    },
    CloudflareAccount {
        account_id: String,
        alert_types: Vec<AlertTypeChoice>,
    },
    /// A new contact point. The user selects it in Grafana.
    GrafanaContactPoint,
    PosthogAlert {
        project_id: String,
        alert_id: String,
    },
    SupabaseProject {
        project_id: String,
    },
}

/// An alert type of Cloudflare with the filters that the user selected.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AlertTypeChoice {
    pub r#type: String,
    #[serde(default)]
    pub filters: BTreeMap<String, Vec<String>>,
}

/// What the app created at the service. The vault keeps it for the cleanup.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(
    tag = "type",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase"
)]
pub enum RegisteredResource {
    ServiceHook {
        organization: String,
        /// The ID, because the user can change the slug.
        project_id: String,
        hook_id: String,
    },
    ProjectAlert {
        organization: String,
        /// The ID, because the user can change the slug.
        project_id: String,
        alert_id: u64,
    },
    ContactPoint {
        namespace: String,
        name: String,
        integration_uid: Option<String>,
    },
    NotificationPolicies {
        account_id: String,
        webhook_id: String,
        policy_ids: Vec<String>,
    },
    AlertDestination {
        project_id: String,
        alert_id: String,
        destination_id: Option<String>,
        hog_function_ids: Vec<String>,
    },
    PlatformWebhook {
        project_id: String,
        endpoint_id: String,
    },
}

/// The kind of a registration in the results of the commands.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum RegistrationKind {
    ServiceHook,
    ProjectAlert,
    ContactPoint,
    NotificationPolicies,
    AlertDestination,
    PlatformWebhook,
}

impl RegisteredResource {
    pub const fn kind(&self) -> RegistrationKind {
        match self {
            Self::ServiceHook { .. } => RegistrationKind::ServiceHook,
            Self::ProjectAlert { .. } => RegistrationKind::ProjectAlert,
            Self::ContactPoint { .. } => RegistrationKind::ContactPoint,
            Self::NotificationPolicies { .. } => RegistrationKind::NotificationPolicies,
            Self::AlertDestination { .. } => RegistrationKind::AlertDestination,
            Self::PlatformWebhook { .. } => RegistrationKind::PlatformWebhook,
        }
    }
}

/// Creates the registration after the user confirmed `name`, which is the name
/// of the affected resource or of the new contact point.
pub async fn create(
    session: Session,
    target: RegistrationTarget,
    name: String,
    url: Secret,
) -> Result<RegisteredResource, CommandError> {
    match (session.service_id, target) {
        (
            ServiceId::Sentry,
            RegistrationTarget::IssueProject {
                organization,
                project,
            },
        ) => create_service_hook(&session, organization, &project, &name, &url).await,
        (
            ServiceId::Glitchtip,
            RegistrationTarget::IssueProject {
                organization,
                project,
            },
        ) => create_project_alert(&session, organization, project, &name, &url).await,
        (ServiceId::Grafana, RegistrationTarget::GrafanaContactPoint) => {
            create_contact_point(&session, &name, &url).await
        }
        (
            ServiceId::Cloudflare,
            RegistrationTarget::CloudflareAccount {
                account_id,
                alert_types,
            },
        ) => create_policies(&session, account_id, &alert_types, &name, &url).await,
        (
            ServiceId::Posthog,
            RegistrationTarget::PosthogAlert {
                project_id,
                alert_id,
            },
        ) => create_alert_destination(&session, project_id, alert_id, &name, &url).await,
        (ServiceId::Supabase, RegistrationTarget::SupabaseProject { project_id }) => {
            create_platform_webhook(&session, project_id, &name, &url).await
        }
        _ => Err(ErrorCode::WrongService.into()),
    }
}

/// Removes a registration. A registration that does not exist any more is not
/// an error. When the user added something of their own to it, this changes
/// nothing and returns `resource-in-use`.
pub async fn remove(
    session: Session,
    resource: RegisteredResource,
    url: Secret,
) -> Result<(), CommandError> {
    let result = match &resource {
        RegisteredResource::ServiceHook {
            organization,
            project_id,
            hook_id,
        } => {
            let path = [
                "api",
                "0",
                "projects",
                organization,
                project_id,
                "hooks",
                hook_id,
            ];
            let result = delete(&session, session.endpoint.directory(&path)?).await;
            if is_missing(&result) {
                // Sentry also answers this way for an organization with another
                // slug, whose hook still exists.
                issues::check_organization(&session, organization).await?;
            }
            result
        }
        RegisteredResource::ProjectAlert {
            organization,
            project_id,
            alert_id,
        } => remove_project_alert(&session, organization, project_id, *alert_id, &url).await,
        RegisteredResource::ContactPoint {
            namespace,
            name,
            integration_uid,
        } => remove_contact_point(&session, namespace, name, integration_uid.as_deref()).await,
        RegisteredResource::NotificationPolicies {
            account_id,
            webhook_id,
            policy_ids,
        } => remove_policies(&session, account_id, webhook_id, policy_ids).await,
        RegisteredResource::AlertDestination {
            project_id,
            alert_id,
            destination_id,
            hog_function_ids,
        } => {
            let path = [
                "api",
                "projects",
                project_id,
                "alerts",
                alert_id,
                "destinations",
                "delete",
            ];
            let body = json!({
                "destination_ids": destination_id.iter().collect::<Vec<_>>(),
                "hog_function_ids": hog_function_ids,
            });
            let url = session.endpoint.directory(&path)?;
            session.send(Method::POST, url, Some(body)).await.map(drop)
        }
        RegisteredResource::PlatformWebhook {
            project_id,
            endpoint_id,
        } => {
            let path = [
                "v2",
                "projects",
                project_id,
                "webhooks",
                "endpoints",
                endpoint_id,
            ];
            delete(&session, session.endpoint.path(&path)?).await
        }
    };
    ignore_missing(result)
}

async fn delete(session: &Session, url: url::Url) -> Result<(), CommandError> {
    session.send(Method::DELETE, url, None).await.map(drop)
}

/// Something that does not exist any more needs no cleanup.
fn ignore_missing(result: Result<(), CommandError>) -> Result<(), CommandError> {
    if is_missing(&result) { Ok(()) } else { result }
}

fn is_missing(result: &Result<(), CommandError>) -> bool {
    matches!(result, Err(error) if error.code == ErrorCode::ResourceNotFound)
}

fn confirm(actual: &str, confirmed: &str) -> Result<(), CommandError> {
    if actual == confirmed {
        Ok(())
    } else {
        Err(ErrorCode::ResourceChanged.into())
    }
}

/// Sends a change whose rejection can say that the service does not offer the
/// registration. `is_unavailable` reads the body of an HTTP 403.
async fn send_optional(
    session: &Session,
    url: url::Url,
    body: Value,
    is_unavailable: impl FnOnce(&Value) -> bool,
) -> Result<Value, CommandError> {
    let answer = session.send_any(Method::POST, url, Some(body)).await?;
    if answer.status == StatusCode::FORBIDDEN
        && answer
            .response
            .json()
            .is_ok_and(|body| is_unavailable(&body))
    {
        return Err(ErrorCode::RegistrationUnavailable.into());
    }
    check_status(answer.status, &answer.response.headers)?;
    answer.response.json()
}

/// Needs the scopes `project:read` and `project:write`.
async fn create_service_hook(
    session: &Session,
    organization: String,
    project: &str,
    name: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    #[derive(Deserialize)]
    struct Hook {
        id: String,
    }

    let project = issues::project(session, &organization, project).await?;
    confirm(&project.name, name)?;
    let path = ["api", "0", "projects", &organization, &project.id, "hooks"];
    // `event.created` would send a webhook for each event of an issue.
    let body = json!({ "url": url.expose(), "events": ["event.alert"] });
    let hook = send_optional(session, session.endpoint.directory(&path)?, body, |body| {
        body["error_type"] == "unavailable_feature"
    })
    .await?;
    let hook: Hook = serde_json::from_value(hook).map_err(|_| ErrorCode::UnreadableResponse)?;
    Ok(RegisteredResource::ServiceHook {
        organization,
        project_id: project.id,
        hook_id: hook.id,
    })
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ProjectAlert {
    id: u64,
    #[serde(default)]
    alert_recipients: Vec<AlertRecipient>,
}

#[derive(Deserialize)]
struct AlertRecipient {
    url: Option<String>,
}

/// Needs the scopes `project:read` and `project:write`.
async fn create_project_alert(
    session: &Session,
    organization: String,
    project: String,
    name: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    let current = issues::project(session, &organization, &project).await?;
    confirm(&current.name, name)?;
    let path = ["api", "0", "projects", &organization, &project, "alerts"];
    // GlitchTip evaluates an alert only when it has a number of events and a
    // time. One event in one minute reports each issue one time.
    let body = json!({
        "name": NAME,
        "quantity": 1,
        "timespanMinutes": 1,
        "uptime": true,
        "alertRecipients": [{ "recipientType": "webhook", "url": url.expose() }],
    });
    let created: ProjectAlert = session
        .send(Method::POST, session.endpoint.directory(&path)?, Some(body))
        .await?
        .json()?;
    Ok(RegisteredResource::ProjectAlert {
        organization,
        project_id: current.id,
        alert_id: created.id,
    })
}

/// Needs the scope `project:admin`.
async fn remove_project_alert(
    session: &Session,
    organization: &str,
    project_id: &str,
    alert_id: u64,
    url: &Secret,
) -> Result<(), CommandError> {
    // GlitchTip takes only the slug, and returns an empty list of alerts for
    // the old slug of a renamed project.
    let projects = issues::all_projects(session, organization).await?;
    let Some(project) = projects.iter().find(|project| project.id == project_id) else {
        return Ok(());
    };
    let path = [
        "api",
        "0",
        "projects",
        organization,
        &project.slug,
        "alerts",
    ];
    let alerts: Vec<ProjectAlert> =
        issues::all_pages(session, &session.endpoint.directory(&path)?).await?;
    let Some(alert) = alerts.into_iter().find(|alert| alert.id == alert_id) else {
        return Ok(());
    };
    // The user can add an email address to the alert of the app, for example.
    let is_own = |recipient: &AlertRecipient| recipient.url.as_deref() == Some(url.expose());
    if !alert.alert_recipients.iter().all(is_own) {
        return Err(ErrorCode::ResourceInUse.into());
    }
    let id = alert_id.to_string();
    delete(
        session,
        session.endpoint.directory(&[&path[..], &[&id]].concat())?,
    )
    .await
}

#[derive(Deserialize)]
struct Receiver {
    metadata: ReceiverMetadata,
    spec: ReceiverSpec,
}

#[derive(Deserialize)]
struct ReceiverMetadata {
    name: String,
}

#[derive(Deserialize)]
struct ReceiverSpec {
    #[serde(default)]
    integrations: Vec<Integration>,
}

#[derive(Deserialize)]
struct Integration {
    uid: Option<String>,
}

fn receivers_path(namespace: &str) -> [&str; 6] {
    let (group, version) = GRAFANA_API
        .split_once('/')
        .expect("the API name has a group and a version");
    ["apis", group, version, "namespaces", namespace, "receivers"]
}

/// Needs the role Editor and Grafana 13 or later. Without the API, the result
/// is `registration-unavailable`.
async fn create_contact_point(
    session: &Session,
    title: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    #[derive(Deserialize)]
    struct FrontendSettings {
        #[serde(default)]
        namespace: String,
    }

    let title = title.trim();
    let length = title.chars().count();
    if length == 0 || length > MAX_NAME_CHARS || title.chars().any(char::is_control) {
        return Err(CommandError::invalid(Field::Resource));
    }
    // The namespace of the organization. Its form differs between Grafana Cloud
    // and the other installations.
    let settings = session.endpoint.path(&["api", "frontend", "settings"])?;
    let FrontendSettings { namespace } = session.get(settings).await?.json()?;
    if namespace.is_empty() {
        return Err(ErrorCode::RegistrationUnavailable.into());
    }

    let body = json!({
        "apiVersion": GRAFANA_API,
        "kind": "Receiver",
        "metadata": { "name": format!("delidev-{}", Uuid::now_v7()) },
        "spec": {
            "title": title,
            "integrations": [{
                "type": "webhook",
                "version": "1",
                "disableResolveMessage": false,
                "settings": { "url": url.expose(), "httpMethod": "POST" },
            }],
        },
    });
    let receiver: Receiver = session
        .send(
            Method::POST,
            session.endpoint.path(&receivers_path(&namespace))?,
            Some(body),
        )
        .await
        .map_err(|error| match error.code {
            ErrorCode::ResourceNotFound => ErrorCode::RegistrationUnavailable.into(),
            _ => error,
        })?
        .json()?;
    Ok(RegisteredResource::ContactPoint {
        namespace,
        // Grafana can replace the name.
        name: receiver.metadata.name,
        integration_uid: receiver
            .spec
            .integrations
            .into_iter()
            .next()
            .and_then(|integration| integration.uid),
    })
}

/// Grafana refuses to delete a contact point that a notification policy or an
/// alert rule uses.
async fn remove_contact_point(
    session: &Session,
    namespace: &str,
    name: &str,
    integration_uid: Option<&str>,
) -> Result<(), CommandError> {
    let path = [&receivers_path(namespace)[..], &[name]].concat();
    let url = session.endpoint.path(&path)?;
    let receiver: Receiver = session.get(url.clone()).await?.json()?;
    // The name can come from the title, so a contact point with the same name
    // can be another one.
    let integrations = &receiver.spec.integrations;
    if integrations
        .iter()
        .any(|integration| integration.uid.as_deref() != integration_uid)
    {
        return Err(ErrorCode::ResourceInUse.into());
    }
    let answer = session.send_any(Method::DELETE, url, None).await?;
    if answer.status == StatusCode::CONFLICT {
        return Err(ErrorCode::ResourceInUse.into());
    }
    check_status(answer.status, &answer.response.headers)
}

#[derive(Deserialize)]
struct Created {
    id: String,
}

#[derive(Deserialize)]
struct Policy {
    id: String,
    #[serde(default)]
    mechanisms: BTreeMap<String, Vec<Mechanism>>,
}

#[derive(Deserialize)]
struct Mechanism {
    id: String,
}

impl Policy {
    fn webhooks(&self) -> impl Iterator<Item = &Mechanism> {
        self.mechanisms.get("webhooks").into_iter().flatten()
    }
}

fn alerting<'a>(account_id: &'a str, rest: &[&'a str]) -> Vec<&'a str> {
    [&["accounts", account_id, "alerting", "v3"][..], rest].concat()
}

/// Needs the token permissions `Account Settings Read` and `Notifications
/// Write`.
async fn create_policies(
    session: &Session,
    account_id: String,
    alert_types: &[AlertTypeChoice],
    name: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    let is_usable = |choice: &AlertTypeChoice| {
        !choice.r#type.is_empty()
            && choice
                .filters
                .iter()
                .all(|(key, values)| !key.is_empty() && !values.is_empty())
    };
    if alert_types.is_empty()
        || alert_types.len() > MAX_ALERT_TYPES
        || !alert_types.iter().all(is_usable)
    {
        return Err(CommandError::invalid(Field::AlertTypes));
    }
    let account = cloudflare::account(session, &account_id).await?;
    confirm(&account.name, name)?;

    let destinations = session
        .endpoint
        .path(&alerting(&account_id, &["destinations", "webhooks"]))?;
    let body = json!({ "name": NAME, "url": url.expose() });
    let webhook: Created = cloudflare::change(session, Method::POST, destinations, body).await?;

    let policies = session
        .endpoint
        .path(&alerting(&account_id, &["policies"]))?;
    let mut policy_ids = Vec::new();
    let mut failure = None;
    for choice in alert_types {
        let mut body = json!({
            "name": format!("{NAME}: {}", choice.r#type),
            "alert_type": choice.r#type,
            "enabled": true,
            "mechanisms": { "webhooks": [{ "id": webhook.id }] },
        });
        if !choice.filters.is_empty() {
            body["filters"] = json!(choice.filters);
        }
        match cloudflare::change::<Created>(session, Method::POST, policies.clone(), body).await {
            Ok(policy) => policy_ids.push(policy.id),
            Err(error) => {
                failure = Some(error);
                break;
            }
        }
    }
    if let Some(failure) = failure {
        // The user sees one failure, so nothing of this attempt may stay.
        let _ = delete_policies(session, &account_id, &webhook.id, &policy_ids).await;
        return Err(failure);
    }
    Ok(RegisteredResource::NotificationPolicies {
        account_id,
        webhook_id: webhook.id,
        policy_ids,
    })
}

async fn delete_policies(
    session: &Session,
    account_id: &str,
    webhook_id: &str,
    policy_ids: &[String],
) -> Result<(), CommandError> {
    for id in policy_ids {
        let path = alerting(account_id, &["policies", id]);
        ignore_missing(delete(session, session.endpoint.path(&path)?).await)?;
    }
    let path = alerting(account_id, &["destinations", "webhooks", webhook_id]);
    delete(session, session.endpoint.path(&path)?).await
}

async fn remove_policies(
    session: &Session,
    account_id: &str,
    webhook_id: &str,
    policy_ids: &[String],
) -> Result<(), CommandError> {
    let url = session
        .endpoint
        .path(&alerting(account_id, &["policies"]))?;
    let policies: Vec<Policy> = cloudflare::read(session, url).await?;
    // The user can send a policy of the app to more destinations, or use its
    // destination in another policy.
    let is_changed = policies.iter().any(|policy| {
        if policy_ids.contains(&policy.id) {
            policy.mechanisms.iter().any(|(kind, items)| {
                items
                    .iter()
                    .any(|item| kind != "webhooks" || item.id != webhook_id)
            })
        } else {
            policy.webhooks().any(|webhook| webhook.id == webhook_id)
        }
    });
    if is_changed {
        return Err(ErrorCode::ResourceInUse.into());
    }
    delete_policies(session, account_id, webhook_id, policy_ids).await
}

/// Needs the scopes `alert:read`, `alert:write` and `hog_function:write`.
async fn create_alert_destination(
    session: &Session,
    project_id: String,
    alert_id: String,
    name: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    #[derive(Deserialize)]
    struct Destination {
        id: Option<String>,
        #[serde(default)]
        hog_function_ids: Vec<String>,
    }

    let alert = posthog::alert(session, &project_id, &alert_id).await?;
    confirm(&alert.name, name)?;
    let path = [
        "api",
        "projects",
        &project_id,
        "alerts",
        &alert_id,
        "destinations",
        "webhook",
    ];
    let body = json!({ "type": "webhook", "webhook_url": url.expose() });
    let destination: Destination = session
        .send(Method::POST, session.endpoint.directory(&path)?, Some(body))
        .await?
        .json()?;
    if destination.id.is_none() && destination.hog_function_ids.is_empty() {
        return Err(ErrorCode::UnreadableResponse.into());
    }
    Ok(RegisteredResource::AlertDestination {
        project_id,
        alert_id,
        destination_id: destination.id,
        hog_function_ids: destination.hog_function_ids,
    })
}

/// Needs the read and write access `Platform webhooks` of a scoped token, and
/// the access that lists the projects.
async fn create_platform_webhook(
    session: &Session,
    project_id: String,
    name: &str,
    url: &Secret,
) -> Result<RegisteredResource, CommandError> {
    #[derive(Deserialize)]
    struct Response {
        data: Created,
    }

    let project = supabase::projects(session.clone())
        .await?
        .into_iter()
        .find(|project| project.id == project_id)
        .ok_or(ErrorCode::ResourceNotFound)?;
    confirm(&project.name, name)?;

    let events = SUPABASE_EVENTS.map(|event| json!({ "type": event }));
    let path = ["v2", "projects", &project_id, "webhooks", "endpoints"];
    let body = json!({ "data": {
        "type": "endpoint",
        "attributes": {
            "url": url.expose(),
            "description": NAME,
            "event_types": events,
            // The API requires a secret. The secret in the URL identifies the
            // sender, and the relay does not check a signature.
            "signing_secret": random_secret()?.expose(),
        },
    } });
    let created = send_optional(session, session.endpoint.path(&path)?, body, |body| {
        // The guide names the first code, and the API schema the second one.
        matches!(
            body["error"]["code"].as_str(),
            Some("access_disabled" | "webhooks_access_disabled")
        )
    })
    .await?;
    let Response { data } =
        serde_json::from_value(created).map_err(|_| ErrorCode::UnreadableResponse)?;
    Ok(RegisteredResource::PlatformWebhook {
        project_id,
        endpoint_id: data.id,
    })
}

fn random_secret() -> Result<Secret, CommandError> {
    let mut bytes = [0; 24];
    getrandom::fill(&mut bytes).map_err(|_| ErrorCode::Internal)?;
    let text: String = bytes.iter().map(|byte| format!("{byte:02x}")).collect();
    Ok(Secret::new(text))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok, respond},
    };

    const URL: &str = "https://relay.test/v1/hooks/endpoint-secret";

    fn register(
        service_id: ServiceId,
        fixture: &Fixture,
        target: Value,
        name: &str,
    ) -> Result<RegisteredResource, CommandError> {
        let target = serde_json::from_value(target).unwrap();
        run(service_id, fixture, |session| {
            create(session, target, name.to_owned(), Secret::new(URL))
        })
    }

    fn unregister(
        service_id: ServiceId,
        fixture: &Fixture,
        resource: &RegisteredResource,
    ) -> Result<(), CommandError> {
        run(service_id, fixture, |session| {
            remove(session, resource.clone(), Secret::new(URL))
        })
    }

    fn body(fixture: &Fixture, index: usize) -> Value {
        serde_json::from_str(&fixture.received()[index].body).unwrap()
    }

    fn project_target() -> Value {
        json!({ "type": "issue-project", "organization": "acme", "project": "web" })
    }

    fn project() -> String {
        ok(json!({ "id": "7", "slug": "web", "name": "Web" }))
    }

    fn is_in_use(result: Result<(), CommandError>) {
        assert_eq!(result, Err(ErrorCode::ResourceInUse.into()));
    }

    #[test]
    fn every_registration_checks_the_confirmed_name() {
        let cases = [
            (ServiceId::Sentry, project_target(), project()),
            (ServiceId::Glitchtip, project_target(), project()),
            (
                ServiceId::Cloudflare,
                json!({
                    "type": "cloudflare-account",
                    "accountId": "a1",
                    "alertTypes": [{ "type": "pages_event_alert" }],
                }),
                ok(json!({ "success": true, "result": { "id": "a1", "name": "Acme" } })),
            ),
            (
                ServiceId::Posthog,
                json!({ "type": "posthog-alert", "projectId": "1", "alertId": "al" }),
                ok(json!({ "id": "al", "name": "Signups" })),
            ),
            (
                ServiceId::Supabase,
                json!({ "type": "supabase-project", "projectId": "abc" }),
                ok(json!([{ "ref": "abc", "name": "Shop", "status": "INACTIVE" }])),
            ),
        ];
        for (service_id, target, answer) in cases {
            let fixture = Fixture::new(vec![answer]);
            assert_eq!(
                register(service_id, &fixture, target, "Other"),
                Err(ErrorCode::ResourceChanged.into()),
                "{service_id:?}"
            );
            assert_eq!(fixture.received().len(), 1);
        }
    }

    #[test]
    fn a_target_of_another_service_sends_nothing() {
        let fixture = Fixture::new(vec![]);
        assert_eq!(
            register(ServiceId::Grafana, &fixture, project_target(), "Web"),
            Err(ErrorCode::WrongService.into())
        );
    }

    #[test]
    fn registers_and_removes_a_sentry_service_hook() {
        let fixture = Fixture::new(vec![
            project(),
            respond(201, &[], r#"{ "id": "h1", "secret": "x" }"#),
            respond(204, &[], ""),
            respond(404, &[], ""),
            ok(json!({ "slug": "acme" })),
            respond(404, &[], ""),
            respond(404, &[], ""),
            respond(403, &[], r#"{ "detail": "no permission" }"#),
        ]);

        let hook = register(ServiceId::Sentry, &fixture, project_target(), "Web").unwrap();
        unregister(ServiceId::Sentry, &fixture, &hook).unwrap();
        // The user already deleted it.
        unregister(ServiceId::Sentry, &fixture, &hook).unwrap();
        // The organization has another slug, so the hook can still exist.
        assert_eq!(
            unregister(ServiceId::Sentry, &fixture, &hook),
            Err(ErrorCode::ResourceChanged.into())
        );
        assert_eq!(
            unregister(ServiceId::Sentry, &fixture, &hook),
            Err(ErrorCode::PermissionDenied.into())
        );

        assert_eq!(
            fixture.lines()[..3],
            [
                "GET /api/0/projects/acme/web/",
                "POST /api/0/projects/acme/7/hooks/",
                "DELETE /api/0/projects/acme/7/hooks/h1/",
            ]
        );
        assert_eq!(
            body(&fixture, 1),
            json!({ "url": URL, "events": ["event.alert"] })
        );
    }

    #[test]
    fn a_missing_feature_is_not_a_missing_permission() {
        let fixture = Fixture::new(vec![
            project(),
            respond(403, &[], r#"{ "error_type": "unavailable_feature" }"#),
            project(),
            respond(403, &[], r#"{ "detail": "no permission" }"#),
        ]);
        for expected in [
            ErrorCode::RegistrationUnavailable,
            ErrorCode::PermissionDenied,
        ] {
            let result = register(ServiceId::Sentry, &fixture, project_target(), "Web");
            assert_eq!(result, Err(expected.into()));
        }
    }

    #[test]
    fn a_glitchtip_alert_with_another_recipient_stays() {
        let alert = |recipients: Value| json!({ "id": 5, "alertRecipients": recipients });
        let own = json!({ "recipientType": "webhook", "url": URL });
        let next = r#"Link: <https://x/>; rel="next"; results="true"; cursor="1:0:0""#;
        let projects = |slug: &str| ok(json!([{ "id": "7", "slug": slug, "name": "Web" }]));
        let fixture = Fixture::new(vec![
            project(),
            respond(201, &[], &alert(json!([own])).to_string()),
            projects("web"),
            ok(json!([alert(
                json!([own, { "recipientType": "email", "url": "" }])
            )])),
            projects("renamed"),
            respond(200, &[next], r#"[{ "id": 4 }]"#),
            ok(json!([alert(json!([own]))])),
            respond(204, &[], ""),
            projects("renamed"),
            ok(json!([])),
            // The user deleted the project, and then renamed the organization.
            ok(json!([])),
            respond(404, &[], ""),
        ]);

        let created = register(ServiceId::Glitchtip, &fixture, project_target(), "Web").unwrap();
        is_in_use(unregister(ServiceId::Glitchtip, &fixture, &created));
        for _ in 0..3 {
            unregister(ServiceId::Glitchtip, &fixture, &created).unwrap();
        }
        assert_eq!(
            unregister(ServiceId::Glitchtip, &fixture, &created),
            Err(ErrorCode::ResourceChanged.into())
        );

        assert_eq!(body(&fixture, 1)["alertRecipients"], json!([own]));
        assert_eq!(body(&fixture, 1)["quantity"], 1);
        assert_eq!(
            fixture.lines()[2..],
            [
                "GET /api/0/organizations/acme/projects/",
                "GET /api/0/projects/acme/web/alerts/",
                "GET /api/0/organizations/acme/projects/",
                "GET /api/0/projects/acme/renamed/alerts/",
                "GET /api/0/projects/acme/renamed/alerts/?cursor=1%3A0%3A0",
                "DELETE /api/0/projects/acme/renamed/alerts/5/",
                "GET /api/0/organizations/acme/projects/",
                "GET /api/0/projects/acme/renamed/alerts/",
                "GET /api/0/organizations/acme/projects/",
                "GET /api/0/organizations/acme/projects/",
            ]
        );
    }

    #[test]
    fn a_used_or_replaced_grafana_contact_point_stays() {
        let receiver = |uid: &str| {
            json!({
                "metadata": { "name": "given" },
                "spec": { "title": "DeliDev", "integrations": [{ "uid": uid, "type": "webhook" }] },
            })
        };
        let fixture = Fixture::new(vec![
            ok(json!({ "namespace": "stacks-12" })),
            respond(201, &[], &receiver("u1").to_string()),
            ok(receiver("u2")),
            ok(receiver("u1")),
            respond(409, &[], "{}"),
            ok(receiver("u1")),
            ok(json!({ "kind": "Status" })),
        ]);
        let target = json!({ "type": "grafana-contact-point" });

        let created = register(ServiceId::Grafana, &fixture, target, "DeliDev").unwrap();
        is_in_use(unregister(ServiceId::Grafana, &fixture, &created));
        is_in_use(unregister(ServiceId::Grafana, &fixture, &created));
        unregister(ServiceId::Grafana, &fixture, &created).unwrap();

        let path =
            "/apis/notifications.alerting.grafana.app/v1beta1/namespaces/stacks-12/receivers";
        let lines = fixture.lines();
        assert_eq!(lines[1], format!("POST {path}"));
        assert_eq!(lines[6], format!("DELETE {path}/given"));
        let sent = body(&fixture, 1);
        assert_eq!(sent["spec"]["title"], "DeliDev");
        assert_eq!(sent["spec"]["integrations"][0]["settings"]["url"], URL);
    }

    #[test]
    fn an_old_grafana_has_no_registration() {
        for answers in [
            vec![ok(json!({}))],
            vec![ok(json!({ "namespace": "default" })), respond(404, &[], "")],
        ] {
            let fixture = Fixture::new(answers);
            let target = json!({ "type": "grafana-contact-point" });
            assert_eq!(
                register(ServiceId::Grafana, &fixture, target, "DeliDev"),
                Err(ErrorCode::RegistrationUnavailable.into())
            );
        }
        let fixture = Fixture::new(vec![]);
        let target = json!({ "type": "grafana-contact-point" });
        assert_eq!(
            register(ServiceId::Grafana, &fixture, target, " "),
            Err(CommandError::invalid(Field::Resource))
        );
    }

    fn cloudflare(result: Value) -> String {
        ok(json!({ "success": true, "result": result }))
    }

    fn cloudflare_target() -> Value {
        json!({
            "type": "cloudflare-account",
            "accountId": "a1",
            "alertTypes": [
                { "type": "pages_event_alert", "filters": { "environment": ["production"] } },
                { "type": "universal_ssl_event_type" },
            ],
        })
    }

    fn policies() -> RegisteredResource {
        RegisteredResource::NotificationPolicies {
            account_id: "a1".into(),
            webhook_id: "w1".into(),
            policy_ids: vec!["p1".into(), "p2".into()],
        }
    }

    #[test]
    fn registers_cloudflare_policies_for_the_selected_alert_types() {
        let fixture = Fixture::new(vec![
            cloudflare(json!({ "id": "a1", "name": "Acme" })),
            cloudflare(json!({ "id": "w1" })),
            cloudflare(json!({ "id": "p1" })),
            cloudflare(json!({ "id": "p2" })),
        ]);

        let created =
            register(ServiceId::Cloudflare, &fixture, cloudflare_target(), "Acme").unwrap();

        assert_eq!(created, policies());
        assert_eq!(body(&fixture, 1), json!({ "name": "DeliDev", "url": URL }));
        assert_eq!(
            body(&fixture, 2),
            json!({
                "name": "DeliDev: pages_event_alert",
                "alert_type": "pages_event_alert",
                "enabled": true,
                "mechanisms": { "webhooks": [{ "id": "w1" }] },
                "filters": { "environment": ["production"] },
            })
        );
        assert_eq!(
            fixture.lines()[1..],
            [
                "POST /accounts/a1/alerting/v3/destinations/webhooks",
                "POST /accounts/a1/alerting/v3/policies",
                "POST /accounts/a1/alerting/v3/policies",
            ]
        );
    }

    #[test]
    fn a_failed_cloudflare_policy_leaves_nothing_behind() {
        let fixture = Fixture::new(vec![
            cloudflare(json!({ "id": "a1", "name": "Acme" })),
            cloudflare(json!({ "id": "w1" })),
            cloudflare(json!({ "id": "p1" })),
            respond(400, &[], "{}"),
            cloudflare(Value::Null),
            cloudflare(Value::Null),
        ]);

        assert_eq!(
            register(ServiceId::Cloudflare, &fixture, cloudflare_target(), "Acme"),
            Err(ErrorCode::RequestRejected.into())
        );
        assert_eq!(
            fixture.lines()[4..],
            [
                "DELETE /accounts/a1/alerting/v3/policies/p1",
                "DELETE /accounts/a1/alerting/v3/destinations/webhooks/w1",
            ]
        );

        for alert_types in [json!([]), json!([{ "type": "" }])] {
            let fixture = Fixture::new(vec![]);
            let target = json!({
                "type": "cloudflare-account",
                "accountId": "a1",
                "alertTypes": alert_types,
            });
            assert_eq!(
                register(ServiceId::Cloudflare, &fixture, target, "Acme"),
                Err(CommandError::invalid(Field::AlertTypes))
            );
        }
    }

    #[test]
    fn cloudflare_policies_that_the_user_changed_stay() {
        let own = json!({ "id": "p1", "mechanisms": { "webhooks": [{ "id": "w1" }] } });
        let foreign = json!({ "id": "x", "mechanisms": { "webhooks": [{ "id": "w9" }] } });
        for changed in [
            json!({ "id": "p2", "mechanisms": {
                "webhooks": [{ "id": "w1" }],
                "email": [{ "id": "a@example.test" }],
            } }),
            json!({ "id": "y", "mechanisms": { "webhooks": [{ "id": "w1" }] } }),
        ] {
            let fixture = Fixture::new(vec![cloudflare(json!([own, foreign, changed]))]);
            is_in_use(unregister(ServiceId::Cloudflare, &fixture, &policies()));
            assert_eq!(fixture.received().len(), 1);
        }

        let fixture = Fixture::new(vec![
            cloudflare(json!([own, foreign])),
            cloudflare(Value::Null),
            respond(404, &[], ""),
            cloudflare(Value::Null),
        ]);
        unregister(ServiceId::Cloudflare, &fixture, &policies()).unwrap();
        assert_eq!(
            fixture.lines()[1..],
            [
                "DELETE /accounts/a1/alerting/v3/policies/p1",
                "DELETE /accounts/a1/alerting/v3/policies/p2",
                "DELETE /accounts/a1/alerting/v3/destinations/webhooks/w1",
            ]
        );
    }

    #[test]
    fn adds_and_deletes_one_posthog_destination() {
        let fixture = Fixture::new(vec![
            ok(json!({ "id": "al", "name": "Signups" })),
            respond(201, &[], r#"{ "id": null, "hog_function_ids": ["f1"] }"#),
            respond(204, &[], ""),
        ]);
        let target = json!({ "type": "posthog-alert", "projectId": "1", "alertId": "al" });

        let created = register(ServiceId::Posthog, &fixture, target, "Signups").unwrap();
        unregister(ServiceId::Posthog, &fixture, &created).unwrap();

        assert_eq!(
            fixture.lines(),
            [
                "GET /api/projects/1/alerts/al/",
                "POST /api/projects/1/alerts/al/destinations/webhook/",
                "POST /api/projects/1/alerts/al/destinations/delete/",
            ]
        );
        assert_eq!(
            body(&fixture, 1),
            json!({ "type": "webhook", "webhook_url": URL })
        );
        assert_eq!(
            body(&fixture, 2),
            json!({ "destination_ids": [], "hog_function_ids": ["f1"] })
        );
    }

    #[test]
    fn registers_a_supabase_webhook_or_reports_the_missing_access() {
        let projects = || ok(json!([{ "ref": "abc", "name": "Shop", "status": "ACTIVE_HEALTHY" }]));
        let target = || json!({ "type": "supabase-project", "projectId": "abc" });
        let fixture = Fixture::new(vec![
            projects(),
            respond(
                201,
                &[],
                r#"{ "data": { "type": "endpoint", "id": "e1" } }"#,
            ),
            ok(json!({ "data": {} })),
        ]);

        let created = register(ServiceId::Supabase, &fixture, target(), "Shop").unwrap();
        unregister(ServiceId::Supabase, &fixture, &created).unwrap();

        assert_eq!(
            fixture.lines()[1..],
            [
                "POST /v2/projects/abc/webhooks/endpoints",
                "DELETE /v2/projects/abc/webhooks/endpoints/e1",
            ]
        );
        let attributes = &body(&fixture, 1)["data"]["attributes"];
        assert_eq!(attributes["url"], URL);
        let secret = attributes["signing_secret"].as_str().unwrap();
        assert!((8..=64).contains(&secret.len()));

        for (code, expected) in [
            ("access_disabled", ErrorCode::RegistrationUnavailable),
            (
                "webhooks_access_disabled",
                ErrorCode::RegistrationUnavailable,
            ),
            ("forbidden", ErrorCode::PermissionDenied),
        ] {
            let body = json!({ "error": { "code": code, "message": "text" } });
            let fixture = Fixture::new(vec![projects(), respond(403, &[], &body.to_string())]);
            assert_eq!(
                register(ServiceId::Supabase, &fixture, target(), "Shop"),
                Err(expected.into())
            );
        }
    }
}
