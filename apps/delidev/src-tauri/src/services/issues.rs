// SPDX-License-Identifier: Apache-2.0

//! Issues of Sentry and GlitchTip. GlitchTip implements this part of the Sentry
//! API, so both services share one client.
//!
//! - <https://docs.sentry.io/api/events/>
//! - <https://app.glitchtip.com/api/docs>

use reqwest::{Method, header::LINK};
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::{Value, json};
use url::Url;

use super::{lenient_count, web_url};
use crate::{
    core::Session,
    error::{CommandError, ErrorCode, Field},
    http::Response,
    service::ServiceId,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::Sentry, ServiceId::Glitchtip];

const PAGE_SIZE: &str = "50";
const DEFAULT_QUERY: &str = "is:unresolved";
const MAX_QUERY_CHARS: usize = 1000;
/// Pages that the app reads to find one item.
const MAX_PAGES: usize = 20;
/// Frames that a latest event returns for each exception.
const MAX_FRAMES: usize = 100;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Organization {
    pub slug: String,
    pub name: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OrganizationPage {
    pub organizations: Vec<Organization>,
    /// `null` on the last page.
    pub next_cursor: Option<String>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum IssueStatus {
    Unresolved,
    Resolved,
    Ignored,
    #[serde(other)]
    Other,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum IssueLevel {
    Sample,
    Debug,
    Info,
    Warning,
    Error,
    Fatal,
    #[default]
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct IssueProject {
    pub id: String,
    pub slug: Option<String>,
    pub name: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Issue {
    pub id: String,
    /// The short ID, or the title of an issue without one. The commands that
    /// change an issue take this value as `issueName`.
    pub name: String,
    pub title: String,
    pub culprit: Option<String>,
    pub level: IssueLevel,
    pub status: IssueStatus,
    pub project: Option<IssueProject>,
    pub event_count: Option<u64>,
    pub user_count: Option<u64>,
    pub first_seen: Option<String>,
    pub last_seen: Option<String>,
    pub web_url: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct IssuePage {
    pub issues: Vec<Issue>,
    /// `null` on the last page.
    pub next_cursor: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct IssueEvent {
    pub id: String,
    pub title: String,
    pub message: Option<String>,
    pub platform: Option<String>,
    pub received_at: Option<String>,
    /// From the outermost to the innermost exception, as the service sends
    /// them.
    pub exceptions: Vec<IssueException>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct IssueException {
    pub r#type: Option<String>,
    pub value: Option<String>,
    /// The newest frame is the last one. The app keeps the newest 100 frames.
    pub frames: Vec<IssueFrame>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct IssueFrame {
    pub file: Option<String>,
    pub function: Option<String>,
    pub line: Option<u64>,
    pub in_app: bool,
}

/// An issue as the services send it.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiIssue {
    id: String,
    short_id: Option<String>,
    #[serde(default)]
    title: String,
    culprit: Option<String>,
    #[serde(default)]
    level: IssueLevel,
    status: IssueStatus,
    project: Option<IssueProject>,
    #[serde(default, deserialize_with = "lenient_count")]
    count: Option<u64>,
    #[serde(default, deserialize_with = "lenient_count")]
    user_count: Option<u64>,
    first_seen: Option<String>,
    last_seen: Option<String>,
    permalink: Option<String>,
}

impl From<ApiIssue> for Issue {
    fn from(issue: ApiIssue) -> Self {
        Self {
            id: issue.id,
            name: issue
                .short_id
                .filter(|name| !name.is_empty())
                .unwrap_or_else(|| issue.title.clone()),
            title: issue.title,
            culprit: issue.culprit,
            level: issue.level,
            status: issue.status,
            project: issue.project,
            event_count: issue.count,
            user_count: issue.user_count,
            first_seen: issue.first_seen,
            last_seen: issue.last_seen,
            web_url: web_url(issue.permalink),
        }
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiEvent {
    #[serde(rename = "eventID")]
    event_id: String,
    #[serde(default)]
    title: String,
    message: Option<String>,
    platform: Option<String>,
    date_received: Option<String>,
    #[serde(default)]
    entries: Vec<ApiEntry>,
}

#[derive(Deserialize)]
struct ApiEntry {
    r#type: String,
    /// The API references do not define the content, so the app reads the parts
    /// that it knows and ignores the rest.
    #[serde(default)]
    data: Value,
}

fn exceptions(entries: &[ApiEntry]) -> Vec<IssueException> {
    let text = |value: &Value| value.as_str().map(str::to_owned);

    entries
        .iter()
        .filter(|entry| entry.r#type == "exception")
        .filter_map(|entry| entry.data["values"].as_array())
        .flatten()
        .map(|exception| {
            let frames = exception["stacktrace"]["frames"]
                .as_array()
                .map_or(&[][..], Vec::as_slice);
            let newest = &frames[frames.len().saturating_sub(MAX_FRAMES)..];
            IssueException {
                r#type: text(&exception["type"]),
                value: text(&exception["value"]),
                frames: newest
                    .iter()
                    .map(|frame| IssueFrame {
                        file: text(&frame["filename"]),
                        function: text(&frame["function"]),
                        line: frame["lineNo"].as_u64(),
                        in_app: frame["inApp"].as_bool().unwrap_or(false),
                    })
                    .collect(),
            }
        })
        .collect()
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Project {
    pub id: String,
    /// The other commands take this value.
    pub slug: String,
    pub name: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProjectPage {
    pub projects: Vec<Project>,
    /// `null` on the last page.
    pub next_cursor: Option<String>,
}

/// Needs the scope `org:read`.
pub async fn projects(
    session: Session,
    organization: String,
    cursor: Option<String>,
) -> Result<ProjectPage, CommandError> {
    let mut url = url(&session, &["organizations", &organization, "projects"])?;
    if let Some(cursor) = cursor {
        url.query_pairs_mut().append_pair("cursor", &cursor);
    }
    let response = session.get(url).await?;
    Ok(ProjectPage {
        projects: response.json()?,
        next_cursor: next_cursor(&response),
    })
}

/// Needs the scope `project:read`. `project` is a slug.
pub async fn project(
    session: &Session,
    organization: &str,
    project: &str,
) -> Result<Project, CommandError> {
    let url = url(session, &["projects", organization, project])?;
    session.get(url).await?.json()
}

/// Reads all projects of an organization. A missing organization is
/// `resource-changed`, because it can have another slug now.
pub async fn all_projects(
    session: &Session,
    organization: &str,
) -> Result<Vec<Project>, CommandError> {
    let url = url(session, &["organizations", organization, "projects"])?;
    all_pages(session, &url).await.map_err(renamed)
}

/// Rejects with `resource-changed` when the organization has another slug now.
pub async fn check_organization(session: &Session, organization: &str) -> Result<(), CommandError> {
    let url = url(session, &["organizations", organization])?;
    session.get(url).await.map(drop).map_err(renamed)
}

fn renamed(error: CommandError) -> CommandError {
    match error.code {
        ErrorCode::ResourceNotFound => ErrorCode::ResourceChanged.into(),
        _ => error,
    }
}

/// Reads a list completely.
pub async fn all_pages<T: DeserializeOwned>(
    session: &Session,
    url: &Url,
) -> Result<Vec<T>, CommandError> {
    let mut items = Vec::new();
    let mut cursor: Option<String> = None;
    for _ in 0..MAX_PAGES {
        let mut page = url.clone();
        if let Some(cursor) = &cursor {
            page.query_pairs_mut().append_pair("cursor", cursor);
        }
        let response = session.get(page).await?;
        items.extend(response.json::<Vec<T>>()?);
        cursor = next_cursor(&response);
        if cursor.is_none() {
            return Ok(items);
        }
    }
    Err(ErrorCode::ResponseTooLarge.into())
}

/// Reads the cursor of the next page from a `Link` header such as
/// `<https://…>; rel="next"; results="true"; cursor="0:100:0"`.
fn next_cursor(response: &Response) -> Option<String> {
    let header = response.headers.get(LINK)?.to_str().ok()?;
    header
        .split(", <")
        .find(|link| link.contains(r#"rel="next""#) && link.contains(r#"results="true""#))
        .and_then(|link| link.split_once(r#"cursor=""#))
        .and_then(|(_, rest)| rest.split_once('"'))
        .map(|(cursor, _)| cursor.to_owned())
}

fn url(session: &Session, segments: &[&str]) -> Result<Url, CommandError> {
    session
        .endpoint
        .directory(&[&["api", "0"], segments].concat())
}

/// Needs the scope `org:read`.
pub async fn organizations(
    session: Session,
    cursor: Option<String>,
) -> Result<OrganizationPage, CommandError> {
    let mut url = url(&session, &["organizations"])?;
    if let Some(cursor) = cursor {
        url.query_pairs_mut().append_pair("cursor", &cursor);
    }
    let response = session.get(url).await?;

    Ok(OrganizationPage {
        organizations: response.json()?,
        next_cursor: next_cursor(&response),
    })
}

/// Needs the scope `event:read`.
pub async fn list(
    session: Session,
    organization: String,
    query: Option<String>,
    cursor: Option<String>,
) -> Result<IssuePage, CommandError> {
    let query = query.unwrap_or_else(|| DEFAULT_QUERY.to_owned());
    if query.chars().count() > MAX_QUERY_CHARS {
        return Err(CommandError::invalid(Field::Query));
    }
    let mut url = url(&session, &["organizations", &organization, "issues"])?;
    url.query_pairs_mut()
        .append_pair("query", &query)
        .append_pair("limit", PAGE_SIZE);
    if let Some(cursor) = cursor {
        url.query_pairs_mut().append_pair("cursor", &cursor);
    }
    let response = session.get(url).await?;

    Ok(IssuePage {
        issues: response
            .json::<Vec<ApiIssue>>()?
            .into_iter()
            .map(Issue::from)
            .collect(),
        next_cursor: next_cursor(&response),
    })
}

/// Needs the scope `event:read`.
pub async fn read(
    session: Session,
    organization: String,
    issue_id: String,
) -> Result<Issue, CommandError> {
    let url = url(
        &session,
        &["organizations", &organization, "issues", &issue_id],
    )?;
    Ok(session.get(url).await?.json::<ApiIssue>()?.into())
}

/// Needs the scope `event:read`.
pub async fn latest_event(
    session: Session,
    organization: String,
    issue_id: String,
) -> Result<IssueEvent, CommandError> {
    let url = url(
        &session,
        &[
            "organizations",
            &organization,
            "issues",
            &issue_id,
            "events",
            "latest",
        ],
    )?;
    let event: ApiEvent = session.get(url).await?.json()?;

    Ok(IssueEvent {
        exceptions: exceptions(&event.entries),
        id: event.event_id,
        title: event.title,
        message: event.message.filter(|message| !message.is_empty()),
        platform: event.platform,
        received_at: event.date_received,
    })
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum IssueChange {
    Resolve,
    Ignore,
}

/// Changes the status of one issue and returns the issue with its new status.
/// Needs the scope `event:write`.
///
/// The request to the service names only the ID. The name that the user saw in
/// the confirmation must therefore still belong to that ID.
pub async fn change(
    session: Session,
    organization: String,
    issue_id: String,
    issue_name: String,
    change: IssueChange,
) -> Result<Issue, CommandError> {
    let issue = read(session.clone(), organization.clone(), issue_id.clone()).await?;
    if issue.name != issue_name {
        return Err(ErrorCode::ResourceChanged.into());
    }
    let (status, value) = match change {
        IssueChange::Resolve => (IssueStatus::Resolved, "resolved"),
        IssueChange::Ignore => (IssueStatus::Ignored, "ignored"),
    };
    let url = url(
        &session,
        &["organizations", &organization, "issues", &issue_id],
    )?;
    session
        .send(Method::PUT, url, Some(json!({ "status": value })))
        .await?;

    Ok(Issue { status, ..issue })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok, respond},
    };

    fn issue(short_id: Value) -> Value {
        json!({
            "id": "42",
            "shortId": short_id,
            "title": "<b>Error</b>",
            "culprit": null,
            "level": "error",
            "status": "unresolved",
            "count": "1200",
            "userCount": 3,
            "firstSeen": "2026-12-01T00:00:00Z",
            "lastSeen": "2026-12-02T00:00:00Z",
            "permalink": "https://sentry.io/organizations/acme/issues/42/",
            "project": { "id": "1", "name": "Web", "slug": "web", "platform": "rust" },
        })
    }

    #[test]
    fn lists_a_page_of_both_services() {
        let link = concat!(
            r#"Link: <https://x/?cursor=0:0:1>; rel="previous"; results="false"; cursor="0:0:1", "#,
            r#"<https://x/?cursor=0:50:0>; rel="next"; results="true"; cursor="0:50:0""#
        );
        for service in [ServiceId::Sentry, ServiceId::Glitchtip] {
            let body = json!([issue(json!("WEB-1"))]).to_string();
            let fixture = Fixture::new(vec![respond(200, &[link], &body)]);

            let page = run(service, &fixture, |session| {
                list(session, "acme".into(), None, Some("0:0:0".into()))
            })
            .unwrap();

            assert_eq!(
                fixture.lines(),
                [
                    "GET /api/0/organizations/acme/issues/?query=is%3Aunresolved&limit=50&\
                     cursor=0%3A0%3A0"
                ]
            );
            assert_eq!(page.next_cursor.as_deref(), Some("0:50:0"));
            assert_eq!(page.issues[0].name, "WEB-1");
            assert_eq!(page.issues[0].event_count, Some(1200));
            assert_eq!(page.issues[0].user_count, Some(3));
            // The text stays as the service sent it. The frontend must not
            // render it as HTML.
            assert_eq!(page.issues[0].title, "<b>Error</b>");
        }
    }

    #[test]
    fn the_last_page_has_no_cursor_and_unknown_values_are_accepted() {
        let mut unusual = issue(Value::Null);
        unusual["status"] = json!("reprocessing");
        unusual["level"] = json!("critical");
        unusual["permalink"] = json!("javascript:alert(1)");
        let link = r#"Link: <https://x/>; rel="next"; results="false"; cursor="0:50:0""#;
        let fixture = Fixture::new(vec![respond(200, &[link], &json!([unusual]).to_string())]);

        let page = run(ServiceId::Sentry, &fixture, |session| {
            list(session, "acme".into(), Some(String::new()), None)
        })
        .unwrap();

        assert_eq!(page.next_cursor, None);
        assert_eq!(page.issues[0].name, "<b>Error</b>");
        assert_eq!(page.issues[0].status, IssueStatus::Other);
        assert_eq!(page.issues[0].level, IssueLevel::Unknown);
        assert_eq!(page.issues[0].web_url, None);
    }

    #[test]
    fn reads_the_latest_exception() {
        let fixture = Fixture::new(vec![ok(json!({
            "eventID": "abc",
            "title": "Error",
            "message": "",
            "dateReceived": "2026-12-02T00:00:00Z",
            "entries": [
                { "type": "breadcrumbs", "data": {} },
                { "type": "exception", "data": { "values": [{
                    "type": "TypeError",
                    "value": "x is undefined",
                    "stacktrace": { "frames": [
                        { "filename": "a.js", "function": "f", "lineNo": 3, "inApp": true },
                        { "filename": null },
                    ] },
                }, { "type": "Cause", "stacktrace": null }] } },
            ],
        }))]);

        let event = run(ServiceId::Glitchtip, &fixture, |session| {
            latest_event(session, "acme".into(), "42".into())
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /api/0/organizations/acme/issues/42/events/latest/"]
        );
        assert_eq!(event.message, None);
        assert_eq!(event.exceptions.len(), 2);
        assert_eq!(event.exceptions[0].r#type.as_deref(), Some("TypeError"));
        assert_eq!(event.exceptions[0].frames[0].line, Some(3));
        assert!(!event.exceptions[0].frames[1].in_app);
    }

    #[test]
    fn changes_only_the_issue_that_the_user_confirmed() {
        for (requested, value, status) in [
            (IssueChange::Resolve, "resolved", IssueStatus::Resolved),
            (IssueChange::Ignore, "ignored", IssueStatus::Ignored),
        ] {
            let fixture = Fixture::new(vec![ok(issue(json!("WEB-1"))), ok(json!({}))]);

            let changed = run(ServiceId::Sentry, &fixture, |session| {
                change(
                    session,
                    "acme".into(),
                    "42".into(),
                    "WEB-1".into(),
                    requested,
                )
            })
            .unwrap();

            assert_eq!(changed.status, status);
            assert_eq!(
                fixture.lines(),
                [
                    "GET /api/0/organizations/acme/issues/42/",
                    "PUT /api/0/organizations/acme/issues/42/",
                ]
            );
            assert_eq!(
                fixture.received()[1].body,
                json!({ "status": value }).to_string()
            );
        }

        let fixture = Fixture::new(vec![ok(issue(json!("WEB-1"))), ok(json!({}))]);
        let result = run(ServiceId::Sentry, &fixture, |session| {
            change(
                session,
                "acme".into(),
                "42".into(),
                "WEB-2".into(),
                IssueChange::Resolve,
            )
        });
        assert_eq!(result, Err(ErrorCode::ResourceChanged.into()));
        assert_eq!(fixture.received().len(), 1);
    }

    #[test]
    fn a_missing_issue_id_never_reaches_the_list_of_all_issues() {
        let fixture = Fixture::new(vec![ok(json!([]))]);

        let result = run(ServiceId::Sentry, &fixture, |session| {
            change(
                session,
                "acme".into(),
                String::new(),
                "WEB-1".into(),
                IssueChange::Resolve,
            )
        });

        assert_eq!(result, Err(CommandError::invalid(Field::Resource)));
        assert!(fixture.received().is_empty());
    }

    #[test]
    fn lists_every_page_of_the_organizations() {
        let link = r#"Link: <https://x/>; rel="next"; results="true"; cursor="0:100:0""#;
        let organization = |slug: &str| json!([{ "id": "1", "slug": slug, "name": "Acme" }]);
        for service in [ServiceId::Sentry, ServiceId::Glitchtip] {
            let first = respond(200, &[link], &organization("acme").to_string());
            let fixture = Fixture::new(vec![first, ok(organization("last"))]);

            let (first, last) = run(service, &fixture, |session| async move {
                let first = organizations(session.clone(), None).await?;
                let last = organizations(session, first.next_cursor.clone()).await?;
                Ok((first, last))
            })
            .unwrap();

            assert_eq!(
                fixture.lines(),
                [
                    "GET /api/0/organizations/",
                    "GET /api/0/organizations/?cursor=0%3A100%3A0",
                ]
            );
            assert_eq!(first.organizations[0].slug, "acme");
            assert_eq!(last.organizations[0].slug, "last");
            assert_eq!(last.next_cursor, None);
        }
    }
}
