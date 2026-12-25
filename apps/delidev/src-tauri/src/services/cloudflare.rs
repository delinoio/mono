// SPDX-License-Identifier: Apache-2.0

//! Zones, DNS records, cache and deployments of Cloudflare.
//!
//! <https://developers.cloudflare.com/api/>

use std::collections::BTreeMap;

use reqwest::Method;
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use url::Url;

use super::{Page, web_url};
use crate::{
    core::Session,
    error::{CommandError, ErrorCode, Field},
    http::Response,
    service::ServiceId,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::Cloudflare];

const PAGE_SIZE: u32 = 50;
/// The largest page of the Pages project list.
const PAGES_PAGE_SIZE: u32 = 10;
const MAX_QUERY_CHARS: usize = 255;
/// URLs in one purge request for the plans Free, Pro and Business.
const MAX_PURGED_URLS: usize = 100;

/// The object around every Cloudflare result.
#[derive(Deserialize)]
struct Envelope<T> {
    success: bool,
    result: Option<T>,
    #[serde(default)]
    result_info: ResultInfo,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct ResultInfo {
    page: Option<f64>,
    per_page: Option<f64>,
    total_count: Option<f64>,
    total_pages: Option<f64>,
}

impl ResultInfo {
    fn next_page(&self) -> Option<u32> {
        let page = self.page?;
        let total = self
            .total_pages
            .or_else(|| Some((self.total_count? / self.per_page?).ceil()))?;
        (page < total).then_some(page as u32 + 1)
    }
}

fn unwrap<T: DeserializeOwned>(response: &Response) -> Result<(T, Option<u32>), CommandError> {
    let envelope: Envelope<T> = response.json()?;
    if !envelope.success {
        return Err(ErrorCode::RequestRejected.into());
    }
    let result = envelope.result.ok_or(ErrorCode::UnreadableResponse)?;
    Ok((result, envelope.result_info.next_page()))
}

/// Reads the result of one page and the number of the next one.
async fn read_page<T: DeserializeOwned>(
    session: &Session,
    mut url: Url,
    page: Option<u32>,
    page_size: u32,
) -> Result<(T, Option<u32>), CommandError> {
    url.query_pairs_mut()
        .append_pair("page", &page.unwrap_or(1).max(1).to_string())
        .append_pair("per_page", &page_size.to_string());
    unwrap(&session.get(url).await?)
}

async fn page<A, T>(
    session: &Session,
    url: Url,
    page: Option<u32>,
    page_size: u32,
) -> Result<Page<T>, CommandError>
where
    A: DeserializeOwned,
    T: From<A>,
{
    let (items, next_page) = read_page::<Vec<A>>(session, url, page, page_size).await?;
    Ok(Page {
        items: items.into_iter().map(T::from).collect(),
        next_page,
    })
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Account {
    pub id: String,
    pub name: String,
}

pub async fn accounts(
    session: Session,
    number: Option<u32>,
) -> Result<Page<Account>, CommandError> {
    let url = session.endpoint.path(&["accounts"])?;
    page::<Account, _>(&session, url, number, PAGE_SIZE).await
}

/// Reads a result that is not a page.
pub async fn read<T: DeserializeOwned>(session: &Session, url: Url) -> Result<T, CommandError> {
    Ok(unwrap(&session.get(url).await?)?.0)
}

/// Sends a change and returns its result.
pub async fn change<T: DeserializeOwned>(
    session: &Session,
    method: Method,
    url: Url,
    body: Value,
) -> Result<T, CommandError> {
    Ok(unwrap(&session.send(method, url, Some(body)).await?)?.0)
}

pub async fn account(session: &Session, id: &str) -> Result<Account, CommandError> {
    read(session, session.endpoint.path(&["accounts", id])?).await
}

/// A kind of alert that Cloudflare can send for an account.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AlertType {
    /// The value that a registration takes.
    pub id: String,
    pub name: String,
    pub description: Option<String>,
    /// The product, for example `Pages`.
    pub category: String,
    pub filters: Vec<AlertFilter>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AlertFilter {
    pub key: String,
    pub is_required: bool,
    pub accepts_many: bool,
    /// The values that Cloudflare accepts. Empty when it does not list them,
    /// for example for the IDs of zones.
    pub values: Vec<AlertFilterValue>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AlertFilterValue {
    #[serde(alias = "ID")]
    pub id: String,
    #[serde(alias = "Description", default)]
    pub description: String,
}

#[derive(Deserialize)]
struct ApiAlertType {
    r#type: String,
    display_name: Option<String>,
    description: Option<String>,
    #[serde(default)]
    filter_options: Option<Vec<ApiAlertFilter>>,
}

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct ApiAlertFilter {
    key: String,
    /// How many values a filter takes, for example `1-n` or `0-1`.
    #[serde(default)]
    range: String,
    #[serde(default)]
    available_values: Option<Vec<AlertFilterValue>>,
}

/// Lists the alert types that the account can use. Needs the token permission
/// `Notifications Read`.
pub async fn alert_types(
    session: Session,
    account_id: String,
) -> Result<Vec<AlertType>, CommandError> {
    let url = session.endpoint.path(&[
        "accounts",
        &account_id,
        "alerting",
        "v3",
        "available_alerts",
    ])?;
    let categories: BTreeMap<String, Vec<ApiAlertType>> = read(&session, url).await?;
    Ok(categories
        .into_iter()
        .flat_map(|(category, types)| {
            types.into_iter().map(move |api| AlertType {
                name: api.display_name.unwrap_or_else(|| api.r#type.clone()),
                id: api.r#type,
                description: api.description,
                category: category.clone(),
                filters: api
                    .filter_options
                    .unwrap_or_default()
                    .into_iter()
                    .map(|filter| AlertFilter {
                        key: filter.key,
                        is_required: !filter.range.is_empty() && !filter.range.starts_with('0'),
                        accepts_many: filter.range.ends_with('n'),
                        values: filter.available_values.unwrap_or_default(),
                    })
                    .collect(),
            })
        })
        .collect())
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum ZoneStatus {
    Initializing,
    Pending,
    Active,
    Moved,
    #[default]
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Zone {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub status: ZoneStatus,
    #[serde(default)]
    pub paused: bool,
    pub account: Account,
}

/// Needs the token permission `Zone Read`.
pub async fn zones(session: Session, number: Option<u32>) -> Result<Page<Zone>, CommandError> {
    let url = session.endpoint.path(&["zones"])?;
    page::<Zone, _>(&session, url, number, PAGE_SIZE).await
}

/// Checks that a zone still has the name that the user confirmed.
async fn confirm_zone(session: &Session, id: &str, name: &str) -> Result<(), CommandError> {
    let url = session.endpoint.path(&["zones", id])?;
    let (zone, _) = unwrap::<Zone>(&session.get(url).await?)?;
    if zone.name == name {
        Ok(())
    } else {
        Err(ErrorCode::ResourceChanged.into())
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum DeploymentStatus {
    #[serde(alias = "idle")]
    Queued,
    #[serde(alias = "active")]
    Running,
    #[serde(alias = "success")]
    Succeeded,
    #[serde(alias = "failure")]
    Failed,
    Canceled,
    Skipped,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum PagesEnvironment {
    Production,
    Preview,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PagesDeployment {
    pub id: String,
    pub short_id: String,
    pub environment: PagesEnvironment,
    pub status: DeploymentStatus,
    /// The build step that `status` describes, for example `build`.
    pub stage: String,
    pub branch: Option<String>,
    pub commit_hash: Option<String>,
    pub commit_message: Option<String>,
    pub created_at: String,
    pub web_url: Option<String>,
}

#[derive(Deserialize)]
struct ApiPagesDeployment {
    id: String,
    short_id: String,
    environment: PagesEnvironment,
    latest_stage: ApiStage,
    #[serde(default)]
    deployment_trigger: Option<ApiTrigger>,
    created_on: String,
    url: Option<String>,
}

#[derive(Deserialize)]
struct ApiStage {
    name: String,
    status: DeploymentStatus,
}

#[derive(Default, Deserialize)]
struct ApiTrigger {
    #[serde(default)]
    metadata: ApiTriggerMetadata,
}

#[derive(Default, Deserialize)]
struct ApiTriggerMetadata {
    branch: Option<String>,
    commit_hash: Option<String>,
    commit_message: Option<String>,
}

impl From<ApiPagesDeployment> for PagesDeployment {
    fn from(deployment: ApiPagesDeployment) -> Self {
        let metadata = deployment.deployment_trigger.unwrap_or_default().metadata;
        Self {
            id: deployment.id,
            short_id: deployment.short_id,
            environment: deployment.environment,
            status: deployment.latest_stage.status,
            stage: deployment.latest_stage.name,
            branch: metadata.branch,
            commit_hash: metadata.commit_hash,
            commit_message: metadata.commit_message,
            created_at: deployment.created_on,
            web_url: web_url(deployment.url),
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PagesProject {
    pub name: String,
    pub production_branch: Option<String>,
    /// `null` before the first deployment.
    pub latest_deployment: Option<PagesDeployment>,
}

#[derive(Deserialize)]
struct ApiPagesProject {
    name: String,
    production_branch: Option<String>,
    latest_deployment: Option<ApiPagesDeployment>,
}

impl From<ApiPagesProject> for PagesProject {
    fn from(project: ApiPagesProject) -> Self {
        Self {
            name: project.name,
            production_branch: project.production_branch,
            latest_deployment: project.latest_deployment.map(PagesDeployment::from),
        }
    }
}

/// Needs the token permission `Pages Read`.
pub async fn pages_projects(
    session: Session,
    account_id: String,
    number: Option<u32>,
) -> Result<Page<PagesProject>, CommandError> {
    let url = session
        .endpoint
        .path(&["accounts", &account_id, "pages", "projects"])?;
    page::<ApiPagesProject, _>(&session, url, number, PAGES_PAGE_SIZE).await
}

/// Needs the token permission `Pages Read`.
pub async fn pages_deployments(
    session: Session,
    account_id: String,
    project_name: String,
    number: Option<u32>,
) -> Result<Page<PagesDeployment>, CommandError> {
    let url = session.endpoint.path(&[
        "accounts",
        &account_id,
        "pages",
        "projects",
        &project_name,
        "deployments",
    ])?;
    page::<ApiPagesDeployment, _>(&session, url, number, PAGES_PAGE_SIZE).await
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Worker {
    pub id: String,
    pub name: String,
    #[serde(alias = "updated_on")]
    pub updated_at: Option<String>,
    /// `null` when the Worker has no deployment.
    #[serde(alias = "deployed_on")]
    pub deployed_at: Option<String>,
}

/// Needs the token permission `Workers Scripts Read`.
pub async fn workers(
    session: Session,
    account_id: String,
    number: Option<u32>,
) -> Result<Page<Worker>, CommandError> {
    let url = session
        .endpoint
        .path(&["accounts", &account_id, "workers", "workers"])?;
    page::<Worker, _>(&session, url, number, PAGE_SIZE).await
}

/// The first deployment of the first page serves the traffic.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct WorkerDeployment {
    pub id: String,
    pub source: String,
    pub message: Option<String>,
    pub author: Option<String>,
    pub created_at: String,
    pub versions: Vec<WorkerVersion>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct WorkerVersion {
    #[serde(alias = "version_id")]
    pub id: String,
    /// Share of the traffic from 0 to 100.
    pub percentage: f64,
}

#[derive(Deserialize)]
struct ApiWorkerDeployments {
    deployments: Vec<ApiWorkerDeployment>,
}

#[derive(Deserialize)]
struct ApiWorkerDeployment {
    id: String,
    source: String,
    created_on: String,
    author_email: Option<String>,
    #[serde(default)]
    annotations: ApiAnnotations,
    #[serde(default)]
    versions: Vec<WorkerVersion>,
}

#[derive(Default, Deserialize)]
struct ApiAnnotations {
    #[serde(rename = "workers/message")]
    message: Option<String>,
}

impl From<ApiWorkerDeployment> for WorkerDeployment {
    fn from(deployment: ApiWorkerDeployment) -> Self {
        Self {
            id: deployment.id,
            source: deployment.source,
            message: deployment.annotations.message,
            author: deployment.author_email,
            created_at: deployment.created_on,
            versions: deployment.versions,
        }
    }
}

/// Needs the token permission `Workers Scripts Read`.
pub async fn worker_deployments(
    session: Session,
    account_id: String,
    worker_name: String,
    number: Option<u32>,
) -> Result<Page<WorkerDeployment>, CommandError> {
    let url = session.endpoint.path(&[
        "accounts",
        &account_id,
        "workers",
        "scripts",
        &worker_name,
        "deployments",
    ])?;
    let (result, next_page) =
        read_page::<ApiWorkerDeployments>(&session, url, number, PAGE_SIZE).await?;
    Ok(Page {
        items: result
            .deployments
            .into_iter()
            .map(WorkerDeployment::from)
            .collect(),
        next_page,
    })
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DnsRecord {
    pub id: String,
    /// The complete name in Punycode.
    pub name: String,
    pub r#type: String,
    pub content: String,
    /// Seconds. `1` means automatic.
    pub ttl: u32,
    pub proxied: bool,
    pub proxiable: bool,
    pub priority: Option<u16>,
    pub comment: Option<String>,
    /// Whether the app can create and update records of this type. It can
    /// delete records of every type.
    pub editable: bool,
}

#[derive(Deserialize)]
struct ApiDnsRecord {
    id: String,
    name: String,
    r#type: String,
    #[serde(default)]
    content: String,
    #[serde(default)]
    ttl: f64,
    #[serde(default)]
    proxied: bool,
    #[serde(default)]
    proxiable: bool,
    priority: Option<f64>,
    comment: Option<String>,
}

impl From<ApiDnsRecord> for DnsRecord {
    fn from(record: ApiDnsRecord) -> Self {
        Self {
            editable: EditableType::parse(&record.r#type).is_some(),
            id: record.id,
            name: record.name,
            r#type: record.r#type,
            content: record.content,
            ttl: record.ttl as u32,
            proxied: record.proxied,
            proxiable: record.proxiable,
            priority: record.priority.map(|priority| priority as u16),
            comment: record.comment,
        }
    }
}

/// Record types whose value is one text. The other types have structured data,
/// which the app only shows.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "UPPERCASE")]
pub enum EditableType {
    A,
    Aaaa,
    Cname,
    Mx,
    Ns,
    Ptr,
    Txt,
}

impl EditableType {
    fn parse(name: &str) -> Option<Self> {
        serde_json::from_value(Value::from(name)).ok()
    }
}

/// The complete editable content of a record.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DnsRecordInput {
    pub r#type: EditableType,
    pub name: String,
    pub content: String,
    #[serde(default = "automatic_ttl")]
    pub ttl: u32,
    #[serde(default)]
    pub proxied: bool,
    /// Required for `MX`.
    pub priority: Option<u16>,
    pub comment: Option<String>,
}

fn automatic_ttl() -> u32 {
    1
}

impl DnsRecordInput {
    fn into_body(self) -> Result<Value, CommandError> {
        let valid = !self.name.trim().is_empty()
            && self.name.chars().count() <= 255
            && !self.content.trim().is_empty()
            && (self.ttl == 1 || (30..=86_400).contains(&self.ttl))
            && (self.r#type == EditableType::Mx) == self.priority.is_some();
        if !valid {
            return Err(CommandError::invalid(Field::Record));
        }
        let mut body = json!({
            "type": self.r#type,
            "name": self.name.trim(),
            "content": self.content.trim(),
            "ttl": self.ttl,
            "comment": self.comment.unwrap_or_default(),
        });
        // Only these types can use the proxy.
        if matches!(
            self.r#type,
            EditableType::A | EditableType::Aaaa | EditableType::Cname
        ) {
            body["proxied"] = self.proxied.into();
        } else if self.proxied {
            return Err(CommandError::invalid(Field::Record));
        }
        if let Some(priority) = self.priority {
            body["priority"] = priority.into();
        }
        Ok(body)
    }
}

/// The record that the user saw in the confirmation. A name can have several
/// records, so the content is part of the identity.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct DnsRecordIdentity {
    pub id: String,
    pub name: String,
    pub r#type: String,
    pub content: String,
}

/// Needs the token permission `DNS Read`.
pub async fn dns_records(
    session: Session,
    zone_id: String,
    search: Option<String>,
    number: Option<u32>,
) -> Result<Page<DnsRecord>, CommandError> {
    let mut url = session.endpoint.path(&["zones", &zone_id, "dns_records"])?;
    if let Some(search) = search.filter(|search| !search.is_empty()) {
        if search.chars().count() > MAX_QUERY_CHARS {
            return Err(CommandError::invalid(Field::Query));
        }
        url.query_pairs_mut().append_pair("search", &search);
    }
    page::<ApiDnsRecord, _>(&session, url, number, PAGE_SIZE).await
}

/// Needs the token permissions `DNS Write` and `Zone Read`.
pub async fn create_dns_record(
    session: Session,
    zone_id: String,
    zone_name: String,
    record: DnsRecordInput,
) -> Result<DnsRecord, CommandError> {
    let body = record.into_body()?;
    confirm_zone(&session, &zone_id, &zone_name).await?;
    let url = session.endpoint.path(&["zones", &zone_id, "dns_records"])?;
    let response = session.send(Method::POST, url, Some(body)).await?;
    Ok(unwrap::<ApiDnsRecord>(&response)?.0.into())
}

/// Checks the record that a change names and returns its URL.
async fn confirm_dns_record(
    session: &Session,
    zone_id: &str,
    expected: &DnsRecordIdentity,
) -> Result<Url, CommandError> {
    let url = session
        .endpoint
        .path(&["zones", zone_id, "dns_records", &expected.id])?;
    let (current, _) = unwrap::<ApiDnsRecord>(&session.get(url.clone()).await?)?;
    let same = current.name == expected.name
        && current.r#type == expected.r#type
        && current.content == expected.content;
    if same {
        Ok(url)
    } else {
        Err(ErrorCode::ResourceChanged.into())
    }
}

/// Needs the token permission `DNS Write`.
pub async fn update_dns_record(
    session: Session,
    zone_id: String,
    expected: DnsRecordIdentity,
    record: DnsRecordInput,
) -> Result<DnsRecord, CommandError> {
    let body = record.into_body()?;
    let url = confirm_dns_record(&session, &zone_id, &expected).await?;
    // `PATCH` keeps the tags and settings that the app does not show.
    let response = session.send(Method::PATCH, url, Some(body)).await?;
    Ok(unwrap::<ApiDnsRecord>(&response)?.0.into())
}

/// Needs the token permission `DNS Write`.
pub async fn delete_dns_record(
    session: Session,
    zone_id: String,
    expected: DnsRecordIdentity,
) -> Result<(), CommandError> {
    let url = confirm_dns_record(&session, &zone_id, &expected).await?;
    session.send(Method::DELETE, url, None).await?;
    Ok(())
}

/// What a purge deletes from the cache of a zone.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(tag = "type", rename_all = "kebab-case")]
pub enum PurgeScope {
    Everything,
    Urls { urls: Vec<String> },
}

/// Needs the token permissions `Cache Purge` and `Zone Read`.
pub async fn purge_cache(
    session: Session,
    zone_id: String,
    zone_name: String,
    scope: PurgeScope,
) -> Result<(), CommandError> {
    let body = match scope {
        PurgeScope::Everything => json!({ "purge_everything": true }),
        PurgeScope::Urls { urls } => {
            let is_web_url = |url: &String| {
                Url::parse(url).is_ok_and(|url| matches!(url.scheme(), "https" | "http"))
            };
            if !(1..=MAX_PURGED_URLS).contains(&urls.len()) || !urls.iter().all(is_web_url) {
                return Err(CommandError::invalid(Field::Urls));
            }
            json!({ "files": urls })
        }
    };
    confirm_zone(&session, &zone_id, &zone_name).await?;
    let url = session.endpoint.path(&["zones", &zone_id, "purge_cache"])?;
    let response = session.send(Method::POST, url, Some(body)).await?;
    unwrap::<Value>(&response)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok},
    };

    fn cloudflare<T, F: Future<Output = Result<T, CommandError>>>(
        fixture: &Fixture,
        work: impl FnOnce(Session) -> F,
    ) -> Result<T, CommandError> {
        run(ServiceId::Cloudflare, fixture, work)
    }

    fn envelope(result: Value) -> String {
        ok(json!({ "success": true, "errors": [], "messages": [], "result": result }))
    }

    fn zone() -> Value {
        json!({
            "id": "z1",
            "name": "example.com",
            "status": "active",
            "account": { "id": "a1", "name": "Acme" },
        })
    }

    fn record(content: &str) -> Value {
        json!({
            "id": "r1",
            "name": "www.example.com",
            "type": "A",
            "content": content,
            "ttl": 1,
            "proxied": true,
            "proxiable": true,
            "comment": null,
        })
    }

    fn identity() -> DnsRecordIdentity {
        serde_json::from_value(record("192.0.2.1")).unwrap()
    }

    fn input(value: Value) -> DnsRecordInput {
        serde_json::from_value(value).unwrap()
    }

    #[test]
    fn lists_alert_types_with_their_filters() {
        let fixture = Fixture::new(vec![ok(json!({ "success": true, "result": {
            "SSL": [{ "type": "universal_ssl_event_type", "display_name": "Universal SSL" }],
            "Pages": [{
                "type": "pages_event_alert",
                "display_name": "Project updates",
                "description": "Deployments",
                "filter_options": [
                    {
                        "Key": "environment",
                        "Range": "1-n",
                        "ComparisonOperator": "==",
                        "AvailableValues": [{ "ID": "production", "Description": "Production" }],
                    },
                    { "Key": "project_id", "Range": "0-1", "AvailableValues": null },
                ],
            }],
        } }))]);

        let types = run(ServiceId::Cloudflare, &fixture, |session| {
            alert_types(session, "a1".into())
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /accounts/a1/alerting/v3/available_alerts"]
        );
        assert_eq!(types[0].id, "pages_event_alert");
        assert_eq!(types[0].category, "Pages");
        let [environment, project] = &types[0].filters[..] else {
            panic!("{types:?}");
        };
        assert!(environment.is_required && environment.accepts_many);
        assert_eq!(environment.values[0].id, "production");
        assert!(!project.is_required && !project.accepts_many);
        assert!(types[1].filters.is_empty());
    }

    #[test]
    fn lists_zones_and_finds_the_next_page() {
        let fixture = Fixture::new(vec![ok(json!({
            "success": true,
            "result": [zone()],
            "result_info": { "page": 2, "per_page": 50, "total_count": 101 },
        }))]);

        let page = cloudflare(&fixture, |session| zones(session, Some(2))).unwrap();

        assert_eq!(fixture.lines(), ["GET /zones?page=2&per_page=50"]);
        assert_eq!(page.items[0].name, "example.com");
        assert_eq!(page.items[0].status, ZoneStatus::Active);
        assert_eq!(page.next_page, Some(3));
    }

    #[test]
    fn a_failed_envelope_is_a_failure() {
        let fixture = Fixture::new(vec![ok(json!({
            "success": false,
            "errors": [{ "code": 1, "message": "secret" }],
            "result": null,
        }))]);

        let result = cloudflare(&fixture, |session| accounts(session, None));

        assert_eq!(result, Err(ErrorCode::RequestRejected.into()));
    }

    #[test]
    fn lists_pages_and_worker_deployments() {
        let deployment = json!({
            "id": "d1",
            "short_id": "d1",
            "environment": "production",
            "latest_stage": { "name": "build", "status": "failure" },
            "deployment_trigger": {
                "type": "github:push",
                "metadata": { "branch": "main", "commit_hash": "abc", "commit_message": "Fix" },
            },
            "created_on": "2026-12-01T00:00:00Z",
            "url": "https://d1.site.pages.dev",
        });
        let fixture = Fixture::new(vec![
            envelope(json!([
                { "name": "site", "production_branch": "main", "latest_deployment": deployment },
                { "name": "empty", "production_branch": "main", "latest_deployment": null },
            ])),
            envelope(json!([deployment])),
            envelope(json!([
                { "id": "w", "name": "api", "deployed_on": "2026-12-01T00:00:00Z", "updated_on": null },
            ])),
            envelope(json!({ "deployments": [{
                "id": "wd",
                "source": "wrangler",
                "strategy": "percentage",
                "created_on": "2026-12-01T00:00:00Z",
                "annotations": { "workers/message": "Release" },
                "versions": [{ "version_id": "v", "percentage": 100 }],
            }] })),
        ]);

        let projects = cloudflare(&fixture, |session| {
            pages_projects(session, "a1".into(), None)
        })
        .unwrap();
        let deployments = cloudflare(&fixture, |session| {
            pages_deployments(session, "a1".into(), "site".into(), None)
        })
        .unwrap();
        let workers = cloudflare(&fixture, |session| workers(session, "a1".into(), None)).unwrap();
        let versions = cloudflare(&fixture, |session| {
            worker_deployments(session, "a1".into(), "api".into(), None)
        })
        .unwrap();

        let latest = projects.items[0].latest_deployment.as_ref().unwrap();
        assert_eq!(latest, &deployments.items[0]);
        assert_eq!(latest.status, DeploymentStatus::Failed);
        assert_eq!(latest.commit_message.as_deref(), Some("Fix"));
        assert_eq!(projects.items[1].latest_deployment, None);
        assert!(workers.items[0].deployed_at.is_some());
        assert_eq!(versions.items[0].versions[0].percentage, 100.0);
        assert_eq!(versions.items[0].message.as_deref(), Some("Release"));
        assert_eq!(
            fixture.lines(),
            [
                "GET /accounts/a1/pages/projects?page=1&per_page=10",
                "GET /accounts/a1/pages/projects/site/deployments?page=1&per_page=10",
                "GET /accounts/a1/workers/workers?page=1&per_page=50",
                "GET /accounts/a1/workers/scripts/api/deployments?page=1&per_page=50",
            ]
        );
    }

    #[test]
    fn follows_the_pages_of_the_worker_deployments() {
        let response = |id: &str, page: u32| {
            ok(json!({
                "success": true,
                "result": { "deployments": [{
                    "id": id,
                    "source": "wrangler",
                    "created_on": "2026-12-01T00:00:00Z",
                }] },
                "result_info": {
                    "page": page, "per_page": 50, "total_count": 51, "total_pages": 2,
                },
            }))
        };
        let fixture = Fixture::new(vec![response("new", 1), response("old", 2)]);

        let (first, last) = run(ServiceId::Cloudflare, &fixture, |session| async move {
            let list =
                |number| worker_deployments(session.clone(), "a1".into(), "api".into(), number);
            let first = list(None).await?;
            let last = list(first.next_page).await?;
            Ok((first, last))
        })
        .unwrap();

        assert_eq!(
            (first.items[0].id.as_str(), first.next_page),
            ("new", Some(2))
        );
        assert_eq!((last.items[0].id.as_str(), last.next_page), ("old", None));
        assert_eq!(
            fixture.lines(),
            [
                "GET /accounts/a1/workers/scripts/api/deployments?page=1&per_page=50",
                "GET /accounts/a1/workers/scripts/api/deployments?page=2&per_page=50",
            ]
        );
    }

    #[test]
    fn cached_values_have_the_same_form_as_new_ones() {
        // The names of a service are aliases, so the cache reads the names that
        // the app writes.
        for status in ["success", "succeeded"] {
            let status: DeploymentStatus = serde_json::from_value(json!(status)).unwrap();
            assert_eq!(serde_json::to_value(status).unwrap(), "succeeded");
        }
        let worker: Worker =
            serde_json::from_value(json!({ "id": "w", "name": "x", "updatedAt": "t" })).unwrap();
        assert_eq!(worker.updated_at.as_deref(), Some("t"));
    }

    #[test]
    fn lists_dns_records_of_every_type() {
        let mut srv = record("0 5 5060 sip.example.com");
        srv["type"] = json!("SRV");
        srv["proxied"] = json!(false);
        let fixture = Fixture::new(vec![envelope(json!([record("192.0.2.1"), srv]))]);

        let page = cloudflare(&fixture, |session| {
            dns_records(session, "z1".into(), Some("www".into()), None)
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /zones/z1/dns_records?search=www&page=1&per_page=50"]
        );
        assert!(page.items[0].editable);
        assert!(!page.items[1].editable);
    }

    #[test]
    fn creates_a_record_in_the_confirmed_zone() {
        let fixture = Fixture::new(vec![envelope(zone()), envelope(record("192.0.2.1"))]);
        let new = input(json!({ "type": "A", "name": " www ", "content": "192.0.2.1" }));

        let created = cloudflare(&fixture, |session| {
            create_dns_record(session, "z1".into(), "example.com".into(), new)
        })
        .unwrap();

        assert_eq!(created.id, "r1");
        assert_eq!(
            fixture.lines(),
            ["GET /zones/z1", "POST /zones/z1/dns_records"]
        );
        let body: Value = serde_json::from_str(&fixture.received()[1].body).unwrap();
        assert_eq!(
            body,
            json!({
                "type": "A",
                "name": "www",
                "content": "192.0.2.1",
                "ttl": 1,
                "proxied": false,
                "comment": "",
            })
        );
    }

    #[test]
    fn updates_and_deletes_only_the_confirmed_record() {
        let new = || {
            input(json!({
                "type": "A",
                "name": "www.example.com",
                "content": "192.0.2.2",
                "ttl": 300,
            }))
        };
        let fixture = Fixture::new(vec![
            envelope(record("192.0.2.1")),
            envelope(record("192.0.2.2")),
            envelope(record("192.0.2.1")),
            envelope(json!({ "id": "r1" })),
            envelope(record("192.0.2.9")),
            envelope(record("192.0.2.9")),
        ]);

        let updated = cloudflare(&fixture, |session| {
            update_dns_record(session, "z1".into(), identity(), new())
        })
        .unwrap();
        cloudflare(&fixture, |session| {
            delete_dns_record(session, "z1".into(), identity())
        })
        .unwrap();
        // Another person changed the content after the confirmation.
        let changed = Err(CommandError::from(ErrorCode::ResourceChanged));
        assert_eq!(
            cloudflare(&fixture, |session| {
                delete_dns_record(session, "z1".into(), identity())
            }),
            changed
        );
        assert_eq!(
            cloudflare(&fixture, |session| {
                update_dns_record(session, "z1".into(), identity(), new())
            })
            .map(|_| ()),
            changed
        );

        assert_eq!(updated.content, "192.0.2.2");
        let path = "/zones/z1/dns_records/r1";
        assert_eq!(
            fixture.lines(),
            ["GET", "PATCH", "GET", "DELETE", "GET", "GET"]
                .map(|method| format!("{method} {path}"))
        );
    }

    #[test]
    fn rejects_unusable_records() {
        for value in [
            json!({ "type": "A", "name": "", "content": "192.0.2.1" }),
            json!({ "type": "A", "name": "x", "content": " " }),
            json!({ "type": "A", "name": "x", "content": "192.0.2.1", "ttl": 29 }),
            json!({ "type": "A", "name": "x", "content": "192.0.2.1", "priority": 1 }),
            json!({ "type": "MX", "name": "x", "content": "mx.example.com" }),
            json!({ "type": "TXT", "name": "x", "content": "a", "proxied": true }),
        ] {
            assert_eq!(
                input(value).into_body(),
                Err(CommandError::invalid(Field::Record))
            );
        }
        assert!(serde_json::from_value::<EditableType>(json!("SRV")).is_err());
    }

    #[test]
    fn purges_only_the_confirmed_zone() {
        let fixture = Fixture::new(vec![
            envelope(zone()),
            envelope(json!({ "id": "z1" })),
            envelope(zone()),
            envelope(json!({ "id": "z1" })),
            envelope(zone()),
        ]);
        let purge = |name: &str, scope: Value| {
            let scope = serde_json::from_value(scope).unwrap();
            cloudflare(&fixture, |session| {
                purge_cache(session, "z1".into(), name.into(), scope)
            })
        };

        purge("example.com", json!({ "type": "everything" })).unwrap();
        purge(
            "example.com",
            json!({ "type": "urls", "urls": ["https://example.com/a.css"] }),
        )
        .unwrap();
        assert_eq!(
            purge("other.com", json!({ "type": "everything" })),
            Err(ErrorCode::ResourceChanged.into())
        );
        for urls in [json!([]), json!(["/a.css"]), json!(["ftp://example.com/a"])] {
            assert_eq!(
                purge("example.com", json!({ "type": "urls", "urls": urls })),
                Err(CommandError::invalid(Field::Urls))
            );
        }

        let received = fixture.received();
        assert_eq!(received.len(), 5);
        assert_eq!(received[1].line, "POST /zones/z1/purge_cache");
        assert_eq!(received[1].body, r#"{"purge_everything":true}"#);
        assert_eq!(
            received[3].body,
            r#"{"files":["https://example.com/a.css"]}"#
        );
    }
}
