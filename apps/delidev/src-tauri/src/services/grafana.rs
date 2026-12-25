// SPDX-License-Identifier: Apache-2.0

//! Alerts, dashboards and silences of Grafana.
//!
//! - <https://github.com/grafana/grafana/blob/main/public/openapi3.json>
//! - <https://github.com/grafana/grafana/blob/main/pkg/services/ngalert/api/tooling/post.json>
//! - <https://grafana.com/docs/grafana/latest/alerting/set-up/configure-rbac/silence-access/>

use std::collections::BTreeMap;

use reqwest::Method;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use time::{OffsetDateTime, format_description::well_known::Rfc3339};

use super::web_url;
use crate::{
    core::Session,
    error::{CommandError, ErrorCode, Field},
    service::ServiceId,
    vault::now_ms,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::Grafana];

const DASHBOARD_PAGE_SIZE: usize = 100;
const MAX_QUERY_CHARS: usize = 1000;
const MAX_MATCHERS: usize = 100;
const MAX_COMMENT_CHARS: usize = 1000;
const MIN_SILENCE_MS: u64 = 60 * 1000;
const MAX_SILENCE_MS: u64 = 365 * 24 * 60 * 60 * 1000;
/// Grafana stores this name as the author of a silence.
const SILENCE_AUTHOR: &str = "DeliDev";

const ALERTMANAGER: [&str; 5] = ["api", "alertmanager", "grafana", "api", "v2"];

/// A firing alert that no silence or other alert suppresses.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Alert {
    /// Identifies the alert while its labels stay the same.
    pub fingerprint: String,
    /// The label `alertname`, or the fingerprint of an alert without it.
    pub name: String,
    pub labels: BTreeMap<String, String>,
    pub annotations: BTreeMap<String, String>,
    pub started_at: Option<String>,
    pub updated_at: Option<String>,
    pub web_url: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiAlert {
    fingerprint: String,
    #[serde(default)]
    labels: BTreeMap<String, String>,
    #[serde(default)]
    annotations: BTreeMap<String, String>,
    starts_at: Option<String>,
    updated_at: Option<String>,
    #[serde(rename = "generatorURL")]
    generator_url: Option<String>,
}

impl From<ApiAlert> for Alert {
    fn from(alert: ApiAlert) -> Self {
        Self {
            name: alert
                .labels
                .get("alertname")
                .unwrap_or(&alert.fingerprint)
                .clone(),
            fingerprint: alert.fingerprint,
            labels: alert.labels,
            annotations: alert.annotations,
            started_at: alert.starts_at,
            updated_at: alert.updated_at,
            web_url: web_url(alert.generator_url),
        }
    }
}

/// Needs `alert.instances:read`, which the role Viewer contains.
pub async fn alerts(session: Session) -> Result<Vec<Alert>, CommandError> {
    let mut url = session
        .endpoint
        .path(&[&ALERTMANAGER[..], &["alerts"]].concat())?;
    url.query_pairs_mut()
        .append_pair("active", "true")
        .append_pair("silenced", "false")
        .append_pair("inhibited", "false");
    let alerts: Vec<ApiAlert> = session.get(url).await?.json()?;
    Ok(alerts.into_iter().map(Alert::from).collect())
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DashboardSummary {
    pub uid: String,
    pub title: String,
    pub folder: Option<String>,
    pub tags: Vec<String>,
    pub web_url: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DashboardPage {
    pub dashboards: Vec<DashboardSummary>,
    pub next_page: Option<u32>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiHit {
    uid: String,
    #[serde(default)]
    title: String,
    folder_title: Option<String>,
    #[serde(default)]
    tags: Vec<String>,
    url: Option<String>,
}

/// Grafana sends links without the origin.
fn own_url(session: &Session, path: Option<&str>) -> Option<String> {
    let base = &session.endpoint.url;
    base.join(path?)
        .ok()
        .filter(|url| url.origin() == base.origin())
        .map(String::from)
}

/// Needs `dashboards:read`, which the role Viewer contains.
pub async fn dashboards(
    session: Session,
    query: Option<String>,
    page: Option<u32>,
) -> Result<DashboardPage, CommandError> {
    let page = page.unwrap_or(1).max(1);
    let mut url = session.endpoint.path(&["api", "search"])?;
    url.query_pairs_mut()
        .append_pair("type", "dash-db")
        .append_pair("limit", &DASHBOARD_PAGE_SIZE.to_string())
        .append_pair("page", &page.to_string());
    if let Some(query) = query {
        if query.chars().count() > MAX_QUERY_CHARS {
            return Err(CommandError::invalid(Field::Query));
        }
        url.query_pairs_mut().append_pair("query", &query);
    }
    let hits: Vec<ApiHit> = session.get(url).await?.json()?;

    Ok(DashboardPage {
        // Grafana does not report the number of pages.
        next_page: (hits.len() == DASHBOARD_PAGE_SIZE).then(|| page.saturating_add(1)),
        dashboards: hits
            .into_iter()
            .map(|hit| DashboardSummary {
                web_url: own_url(&session, hit.url.as_deref()),
                uid: hit.uid,
                title: hit.title,
                folder: hit.folder_title,
                tags: hit.tags,
            })
            .collect(),
    })
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Dashboard {
    pub uid: String,
    pub title: String,
    pub description: Option<String>,
    pub folder: Option<String>,
    pub tags: Vec<String>,
    pub updated_at: Option<String>,
    pub web_url: Option<String>,
    /// Panels in the order of the dashboard. Panels of a collapsed row follow
    /// their row.
    pub panels: Vec<Panel>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Panel {
    pub id: Option<u64>,
    pub title: String,
    pub description: Option<String>,
    /// The visualization, for example `timeseries`. A row has the kind `row`.
    pub kind: String,
}

#[derive(Deserialize)]
struct ApiDashboard {
    /// The dashboard model. The API reference defines it as any JSON.
    dashboard: Value,
    #[serde(default)]
    meta: ApiDashboardMeta,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiDashboardMeta {
    folder_title: Option<String>,
    updated: Option<String>,
    url: Option<String>,
}

fn text(value: &Value) -> Option<String> {
    value
        .as_str()
        .filter(|text| !text.is_empty())
        .map(str::to_owned)
}

fn collect_panels(model: &Value, panels: &mut Vec<Panel>) {
    for panel in model["panels"].as_array().into_iter().flatten() {
        panels.push(Panel {
            id: panel["id"].as_u64(),
            title: text(&panel["title"]).unwrap_or_default(),
            description: text(&panel["description"]),
            kind: text(&panel["type"]).unwrap_or_default(),
        });
        // Only a collapsed row contains panels, so the depth is at most two.
        if panel["type"] == "row" {
            collect_panels(panel, panels);
        }
    }
}

/// Needs `dashboards:read`, which the role Viewer contains.
pub async fn dashboard(session: Session, uid: String) -> Result<Dashboard, CommandError> {
    let url = session.endpoint.path(&["api", "dashboards", "uid", &uid])?;
    let ApiDashboard { dashboard, meta } = session.get(url).await?.json()?;
    if !dashboard.is_object() {
        return Err(ErrorCode::UnreadableResponse.into());
    }
    let mut panels = Vec::new();
    collect_panels(&dashboard, &mut panels);

    Ok(Dashboard {
        uid,
        title: text(&dashboard["title"]).unwrap_or_default(),
        description: text(&dashboard["description"]),
        folder: meta.folder_title,
        tags: dashboard["tags"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(text)
            .collect(),
        updated_at: meta.updated,
        web_url: own_url(&session, meta.url.as_deref()),
        panels,
    })
}

/// A condition for one label. A silence applies to an alert that meets all of
/// its conditions.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Matcher {
    pub name: String,
    pub value: String,
    #[serde(default)]
    pub is_regex: bool,
    #[serde(default = "default_is_equal")]
    pub is_equal: bool,
}

fn default_is_equal() -> bool {
    true
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Silence {
    pub id: String,
    pub matchers: Vec<Matcher>,
    pub starts_at_ms: u64,
    pub ends_at_ms: u64,
}

#[derive(Deserialize)]
struct ApiSilence {
    #[serde(rename = "silenceID")]
    silence_id: String,
}

fn rfc3339(ms: u64) -> Result<String, CommandError> {
    OffsetDateTime::from_unix_timestamp_nanos(i128::from(ms) * 1_000_000)
        .ok()
        .and_then(|time| time.format(&Rfc3339).ok())
        .ok_or_else(|| ErrorCode::Internal.into())
}

/// Creates a silence. The matchers define everything that it affects, so the
/// frontend can name it completely in the confirmation.
///
/// Needs `alert.instances:create`, or `alert.silences:create` for the folder
/// when a matcher names the rule. The role Editor contains both.
pub async fn create_silence(
    session: Session,
    matchers: Vec<Matcher>,
    duration_ms: u64,
    comment: String,
) -> Result<Silence, CommandError> {
    // A matcher that also accepts an absent label would silence every alert.
    let selects = |matcher: &Matcher| matcher.is_equal && !matcher.value.is_empty();
    if matchers.len() > MAX_MATCHERS
        || matchers.iter().any(|matcher| matcher.name.is_empty())
        || !matchers.iter().any(selects)
    {
        return Err(CommandError::invalid(Field::Matchers));
    }
    if !(MIN_SILENCE_MS..=MAX_SILENCE_MS).contains(&duration_ms) {
        return Err(CommandError::invalid(Field::Duration));
    }
    let comment = comment.trim();
    if comment.is_empty() || comment.chars().count() > MAX_COMMENT_CHARS {
        return Err(CommandError::invalid(Field::Comment));
    }

    let starts_at_ms = now_ms();
    let ends_at_ms = starts_at_ms + duration_ms;
    let url = session
        .endpoint
        .path(&[&ALERTMANAGER[..], &["silences"]].concat())?;
    let body = json!({
        "matchers": matchers,
        "startsAt": rfc3339(starts_at_ms)?,
        "endsAt": rfc3339(ends_at_ms)?,
        "createdBy": SILENCE_AUTHOR,
        "comment": comment,
    });
    let created: ApiSilence = session.send(Method::POST, url, Some(body)).await?.json()?;

    Ok(Silence {
        id: created.silence_id,
        matchers,
        starts_at_ms,
        ends_at_ms,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok, respond},
    };

    fn grafana<T, F: Future<Output = Result<T, CommandError>>>(
        fixture: &Fixture,
        work: impl FnOnce(Session) -> F,
    ) -> Result<T, CommandError> {
        run(ServiceId::Grafana, fixture, work)
    }

    #[test]
    fn lists_only_firing_alerts() {
        let fixture = Fixture::new(vec![ok(json!([
            {
                "fingerprint": "f1",
                "labels": { "alertname": "High load", "severity": "page" },
                "annotations": { "summary": "CPU" },
                "startsAt": "2026-12-01T00:00:00Z",
                "endsAt": "2026-12-01T01:00:00Z",
                "updatedAt": "2026-12-01T00:30:00Z",
                "receivers": [],
                "status": { "state": "active", "silencedBy": [], "inhibitedBy": [] },
                "generatorURL": "https://grafana.test/alerting/1/view",
            },
            { "fingerprint": "f2", "labels": {}, "annotations": {} },
        ]))]);

        let alerts = grafana(&fixture, alerts).unwrap();

        assert_eq!(
            fixture.lines(),
            [
                "GET /api/alertmanager/grafana/api/v2/alerts?active=true&silenced=false&\
                 inhibited=false"
            ]
        );
        assert_eq!(alerts[0].name, "High load");
        assert_eq!(alerts[0].annotations["summary"], "CPU");
        assert_eq!(alerts[1].name, "f2");
    }

    #[test]
    fn lists_dashboards_with_links_to_the_own_server() {
        let fixture = Fixture::new(vec![ok(json!([
            { "uid": "a", "title": "One", "url": "/d/a/one", "tags": ["x"], "folderTitle": "Ops" },
            { "uid": "b", "title": "Two", "url": "//other.test/d/b" },
        ]))]);

        let page = grafana(&fixture, |session| {
            dashboards(session, Some("on e".into()), Some(2))
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /api/search?type=dash-db&limit=100&page=2&query=on+e"]
        );
        assert_eq!(page.next_page, None);
        assert_eq!(
            page.dashboards[0].web_url,
            Some(format!("{}d/a/one", fixture.url))
        );
        assert_eq!(page.dashboards[1].web_url, None);
    }

    #[test]
    fn a_full_page_has_a_next_page() {
        let hits = vec![json!({ "uid": "a", "title": "x" }); DASHBOARD_PAGE_SIZE];
        let fixture = Fixture::new(vec![ok(json!(hits))]);

        let page = grafana(&fixture, |session| dashboards(session, None, None)).unwrap();

        assert_eq!(page.next_page, Some(2));
    }

    #[test]
    fn reads_the_panels_of_a_dashboard() {
        let fixture = Fixture::new(vec![ok(json!({
            "dashboard": {
                "title": "One",
                "tags": ["x"],
                "panels": [
                    { "id": 1, "type": "timeseries", "title": "CPU" },
                    { "id": 2, "type": "row", "title": "More", "panels": [
                        { "id": 3, "type": "stat", "title": "Users", "description": "Now" },
                    ] },
                ],
            },
            "meta": { "updated": "2026-12-01T00:00:00Z", "url": "/d/a/one" },
        }))]);

        let dashboard = grafana(&fixture, |session| dashboard(session, "a".into())).unwrap();

        assert_eq!(fixture.lines(), ["GET /api/dashboards/uid/a"]);
        let titles: Vec<_> = dashboard.panels.iter().map(|panel| &panel.title).collect();
        assert_eq!(titles, ["CPU", "More", "Users"]);
        assert_eq!(dashboard.panels[2].description.as_deref(), Some("Now"));
    }

    fn matcher(name: &str, value: &str, is_equal: bool) -> Matcher {
        Matcher {
            name: name.into(),
            value: value.into(),
            is_regex: false,
            is_equal,
        }
    }

    #[test]
    fn creates_a_silence_for_the_confirmed_labels() {
        let fixture = Fixture::new(vec![respond(202, &[], r#"{"silenceID":"s1"}"#)]);
        let matchers = vec![matcher("alertname", "High load", true)];

        let silence = grafana(&fixture, |session| {
            create_silence(session, matchers.clone(), 3_600_000, " Deploy ".into())
        })
        .unwrap();

        assert_eq!(silence.id, "s1");
        assert_eq!(silence.matchers, matchers);
        let request = fixture.received().remove(0);
        assert_eq!(
            request.line,
            "POST /api/alertmanager/grafana/api/v2/silences"
        );
        let body: Value = serde_json::from_str(&request.body).unwrap();
        assert_eq!(body["comment"], "Deploy");
        assert_eq!(body["createdBy"], "DeliDev");
        assert_eq!(body["startsAt"], rfc3339(silence.starts_at_ms).unwrap());
        assert_eq!(body["endsAt"], rfc3339(silence.ends_at_ms).unwrap());
        assert_eq!(
            body["matchers"],
            json!([{
                "name": "alertname",
                "value": "High load",
                "isRegex": false,
                "isEqual": true,
            }])
        );
        // Grafana rejects an unknown ID instead of creating a silence.
        assert!(body.get("id").is_none());
    }

    #[test]
    fn rejects_a_silence_that_could_match_every_alert() {
        let fixture = Fixture::new(vec![]);
        let create = |matchers: Vec<Matcher>, duration, comment: &str| {
            grafana(&fixture, |session| {
                create_silence(session, matchers, duration, comment.into())
            })
        };
        let valid = || vec![matcher("a", "b", true)];

        for matchers in [
            vec![],
            vec![matcher("a", "", true)],
            vec![matcher("a", "b", false)],
            vec![matcher("a", "b", true), matcher("", "b", true)],
        ] {
            assert_eq!(
                create(matchers, MIN_SILENCE_MS, "x"),
                Err(CommandError::invalid(Field::Matchers))
            );
        }
        assert_eq!(
            create(valid(), MIN_SILENCE_MS - 1, "x"),
            Err(CommandError::invalid(Field::Duration))
        );
        assert_eq!(
            create(valid(), MIN_SILENCE_MS, " "),
            Err(CommandError::invalid(Field::Comment))
        );
        assert!(fixture.received().is_empty());
    }

    #[test]
    fn formats_times_as_rfc_3339() {
        assert_eq!(rfc3339(0).unwrap(), "1970-01-01T00:00:00Z");
        assert_eq!(rfc3339(1_500).unwrap(), "1970-01-01T00:00:01.5Z");
    }
}
