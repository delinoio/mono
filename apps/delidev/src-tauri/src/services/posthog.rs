// SPDX-License-Identifier: Apache-2.0

//! Saved insights and dashboards of PostHog.
//!
//! <https://posthog.com/docs/api>

use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::Value;
use url::Url;

use super::Page;
use crate::{
    core::Session,
    error::{CommandError, Field},
    service::ServiceId,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::Posthog];

const PAGE_SIZE: u32 = 50;
const MAX_QUERY_CHARS: usize = 1000;
/// Rows of a table result that the app returns.
const MAX_ROWS: usize = 1000;

#[derive(Deserialize)]
struct ApiPage<T> {
    next: Option<String>,
    results: Vec<T>,
}

async fn page<A, T>(
    session: &Session,
    mut url: Url,
    number: Option<u32>,
    convert: impl Fn(A) -> T,
) -> Result<Page<T>, CommandError>
where
    A: DeserializeOwned,
{
    let number = number.unwrap_or(1).max(1);
    let offset = u64::from(number - 1) * u64::from(PAGE_SIZE);
    url.query_pairs_mut()
        .append_pair("limit", &PAGE_SIZE.to_string())
        .append_pair("offset", &offset.to_string());
    let page: ApiPage<A> = session.get(url).await?.json()?;
    Ok(Page {
        next_page: page.next.map(|_| number.saturating_add(1)),
        items: page.results.into_iter().map(convert).collect(),
    })
}

fn add_search(url: &mut Url, search: Option<String>) -> Result<(), CommandError> {
    if let Some(search) = search.filter(|search| !search.is_empty()) {
        if search.chars().count() > MAX_QUERY_CHARS {
            return Err(CommandError::invalid(Field::Query));
        }
        url.query_pairs_mut().append_pair("search", &search);
    }
    Ok(())
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Organization {
    pub id: String,
    pub name: String,
}

/// Needs the scope `organization:read`.
pub async fn organizations(
    session: Session,
    number: Option<u32>,
) -> Result<Page<Organization>, CommandError> {
    let url = session.endpoint.directory(&["api", "organizations"])?;
    page(&session, url, number, |organization| organization).await
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Project {
    pub id: String,
    pub name: String,
}

#[derive(Deserialize)]
struct ApiProject {
    id: u64,
    name: String,
}

/// Needs the scope `project:read`.
pub async fn projects(
    session: Session,
    organization_id: String,
    number: Option<u32>,
) -> Result<Page<Project>, CommandError> {
    let url =
        session
            .endpoint
            .directory(&["api", "organizations", &organization_id, "projects"])?;
    page(&session, url, number, |project: ApiProject| Project {
        id: project.id.to_string(),
        name: project.name,
    })
    .await
}

/// An alert on an insight.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Alert {
    pub id: String,
    /// The ID of an alert without a name.
    pub name: String,
    pub insight_name: Option<String>,
    pub enabled: bool,
}

#[derive(Deserialize)]
struct ApiAlert {
    id: String,
    name: Option<String>,
    insight_display_name: Option<String>,
    #[serde(default)]
    enabled: bool,
}

impl From<ApiAlert> for Alert {
    fn from(alert: ApiAlert) -> Self {
        Self {
            name: not_empty(alert.name).unwrap_or_else(|| alert.id.clone()),
            id: alert.id,
            insight_name: not_empty(alert.insight_display_name),
            enabled: alert.enabled,
        }
    }
}

/// Needs the scope `alert:read`.
pub async fn alerts(
    session: Session,
    project_id: String,
    number: Option<u32>,
) -> Result<Page<Alert>, CommandError> {
    let url = session
        .endpoint
        .directory(&["api", "projects", &project_id, "alerts"])?;
    page(&session, url, number, |alert: ApiAlert| Alert::from(alert)).await
}

/// Needs the scope `alert:read`.
pub async fn alert(
    session: &Session,
    project_id: &str,
    alert_id: &str,
) -> Result<Alert, CommandError> {
    let url = session
        .endpoint
        .directory(&["api", "projects", project_id, "alerts", alert_id])?;
    let alert: ApiAlert = session.get(url).await?.json()?;
    Ok(alert.into())
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct InsightSummary {
    /// The short ID, which `posthog_insight_read` takes.
    pub id: String,
    pub name: String,
    pub description: Option<String>,
    /// The kind of the query, for example `TrendsQuery` or `HogQLQuery`.
    pub kind: Option<String>,
    pub updated_at: Option<String>,
    pub web_url: Option<String>,
}

#[derive(Deserialize)]
struct ApiInsight {
    short_id: String,
    name: Option<String>,
    derived_name: Option<String>,
    description: Option<String>,
    #[serde(default)]
    query: Value,
    last_modified_at: Option<String>,
    last_refresh: Option<String>,
    #[serde(default)]
    result: Value,
    columns: Option<Vec<String>>,
}

fn not_empty(text: Option<String>) -> Option<String> {
    text.filter(|text| !text.is_empty())
}

/// A page of the PostHog web app.
fn web_page(session: &Session, project_id: &str, kind: &str, id: &str) -> Option<String> {
    session
        .endpoint
        .path(&["project", project_id, kind, id])
        .ok()
        .map(String::from)
}

impl ApiInsight {
    fn summary(&self, session: &Session, project_id: &str) -> InsightSummary {
        // A visualization wraps the query that has the data.
        let query = match &self.query["source"] {
            Value::Object(_) => &self.query["source"],
            _ => &self.query,
        };
        InsightSummary {
            id: self.short_id.clone(),
            name: not_empty(self.name.clone())
                .or_else(|| not_empty(self.derived_name.clone()))
                .unwrap_or_else(|| self.short_id.clone()),
            description: not_empty(self.description.clone()),
            kind: query["kind"].as_str().map(str::to_owned),
            updated_at: self.last_modified_at.clone(),
            web_url: web_page(session, project_id, "insights", &self.short_id),
        }
    }
}

/// Lists saved insights without results. Needs the scope `insight:read`.
pub async fn insights(
    session: Session,
    project_id: String,
    search: Option<String>,
    number: Option<u32>,
) -> Result<Page<InsightSummary>, CommandError> {
    let mut url = session
        .endpoint
        .directory(&["api", "projects", &project_id, "insights"])?;
    url.query_pairs_mut()
        .append_pair("saved", "true")
        .append_pair("basic", "true")
        .append_pair("order", "-last_modified_at");
    add_search(&mut url, search)?;
    page(&session, url, number, |insight: ApiInsight| {
        insight.summary(&session, &project_id)
    })
    .await
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Insight {
    #[serde(flatten)]
    pub summary: InsightSummary,
    /// When PostHog calculated the result.
    pub calculated_at: Option<String>,
    pub result: InsightResult,
}

/// The result of an insight in a form that a chart or table can show.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "kebab-case")]
pub enum InsightResult {
    /// Values over time, for example trends, stickiness and lifecycle.
    Series { series: Vec<Series> },
    /// Funnel steps. A breakdown has one group for each value.
    Funnel { groups: Vec<FunnelGroup> },
    /// Rows of an SQL insight. The app returns the first 1000 rows.
    Table {
        columns: Vec<String>,
        rows: Vec<Vec<Value>>,
    },
    /// PostHog has no result, or the app does not know its form.
    Unsupported,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Series {
    pub label: String,
    pub points: Vec<Point>,
    /// The single number of the series, for example the sum of its points.
    pub total: Option<f64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Point {
    /// The day or time of the value.
    pub label: String,
    pub value: Option<f64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct FunnelGroup {
    pub breakdown: Option<String>,
    pub steps: Vec<FunnelStep>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct FunnelStep {
    pub name: String,
    pub count: f64,
}

/// Text of a label that PostHog sends as a string, a number or a list.
fn label(value: &Value) -> Option<String> {
    match value {
        Value::String(text) => not_empty(Some(text.clone())),
        Value::Number(number) => Some(number.to_string()),
        Value::Array(parts) => {
            let parts: Vec<_> = parts.iter().filter_map(label).collect();
            not_empty(Some(parts.join(", ")))
        }
        _ => None,
    }
}

/// PostHog does not define the form of `result` in its API reference. The types
/// `TrendResult` and `FunnelStep` of its web app define the fields below.
/// <https://github.com/PostHog/posthog/blob/master/frontend/src/types.ts>
fn insight_result(result: &Value, columns: Option<Vec<String>>) -> InsightResult {
    let Some(items) = result.as_array() else {
        return InsightResult::Unsupported;
    };
    if let Some(columns) = columns
        && items.iter().all(Value::is_array)
    {
        return InsightResult::Table {
            columns,
            rows: items
                .iter()
                .take(MAX_ROWS)
                .filter_map(|row| row.as_array().cloned())
                .collect(),
        };
    }

    let is_series = |item: &Value| item["data"].is_array();
    let is_step = |item: &Value| item["order"].is_u64() && item["count"].is_number();
    let is_steps = |item: &Value| {
        item.as_array()
            .is_some_and(|steps| !steps.is_empty() && steps.iter().all(is_step))
    };
    if items.is_empty() {
        InsightResult::Unsupported
    } else if items.iter().all(is_series) {
        InsightResult::Series {
            series: items.iter().map(series).collect(),
        }
    } else if items.iter().all(is_step) {
        InsightResult::Funnel {
            groups: vec![funnel_group(items)],
        }
    } else if items.iter().all(is_steps) {
        InsightResult::Funnel {
            groups: items
                .iter()
                .filter_map(Value::as_array)
                .map(|steps| funnel_group(steps))
                .collect(),
        }
    } else {
        InsightResult::Unsupported
    }
}

fn series(item: &Value) -> Series {
    let labels = ["days", "labels"]
        .into_iter()
        .find_map(|key| item[key].as_array().filter(|labels| !labels.is_empty()));
    Series {
        label: label(&item["label"])
            .or_else(|| label(&item["breakdown_value"]))
            .unwrap_or_default(),
        points: item["data"]
            .as_array()
            .into_iter()
            .flatten()
            .enumerate()
            .map(|(index, value)| Point {
                label: labels
                    .and_then(|labels| labels.get(index))
                    .and_then(label)
                    .unwrap_or_default(),
                value: value.as_f64(),
            })
            .collect(),
        total: item["aggregated_value"]
            .as_f64()
            .or_else(|| item["count"].as_f64()),
    }
}

fn funnel_group(steps: &[Value]) -> FunnelGroup {
    FunnelGroup {
        breakdown: steps
            .first()
            .and_then(|step| label(&step["breakdown_value"])),
        steps: steps
            .iter()
            .map(|step| FunnelStep {
                name: label(&step["custom_name"])
                    .or_else(|| label(&step["name"]))
                    .unwrap_or_default(),
                count: step["count"].as_f64().unwrap_or_default(),
            })
            .collect(),
    }
}

/// Reads one insight with its result. PostHog calculates the result when it has
/// no recent one. Needs the scope `insight:read`.
pub async fn insight(
    session: Session,
    project_id: String,
    insight_id: String,
) -> Result<Insight, CommandError> {
    let mut url =
        session
            .endpoint
            .directory(&["api", "projects", &project_id, "insights", &insight_id])?;
    url.query_pairs_mut().append_pair("refresh", "blocking");
    let insight: ApiInsight = session.get(url).await?.json()?;

    Ok(Insight {
        summary: insight.summary(&session, &project_id),
        calculated_at: insight.last_refresh,
        result: insight_result(&insight.result, insight.columns),
    })
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DashboardSummary {
    pub id: String,
    pub name: String,
    pub description: Option<String>,
    pub pinned: bool,
    pub web_url: Option<String>,
}

#[derive(Deserialize)]
struct ApiDashboard {
    id: u64,
    name: Option<String>,
    description: Option<String>,
    #[serde(default)]
    pinned: bool,
    tiles: Option<Vec<ApiTile>>,
}

impl ApiDashboard {
    fn summary(&self, session: &Session, project_id: &str) -> DashboardSummary {
        let id = self.id.to_string();
        DashboardSummary {
            name: not_empty(self.name.clone()).unwrap_or_else(|| id.clone()),
            description: not_empty(self.description.clone()),
            pinned: self.pinned,
            web_url: web_page(session, project_id, "dashboard", &id),
            id,
        }
    }
}

/// The API reference defines a tile as any object.
#[derive(Deserialize)]
struct ApiTile {
    insight: Option<ApiInsight>,
    text: Option<ApiText>,
}

#[derive(Deserialize)]
struct ApiText {
    body: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Dashboard {
    #[serde(flatten)]
    pub summary: DashboardSummary,
    pub tiles: Vec<Tile>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "kebab-case")]
pub enum Tile {
    /// An insight without its result.
    Insight { insight: InsightSummary },
    /// Markdown text from the service.
    Text { text: String },
    /// A tile that the app cannot show.
    Unsupported,
}

/// Needs the scope `dashboard:read`.
pub async fn dashboards(
    session: Session,
    project_id: String,
    search: Option<String>,
    number: Option<u32>,
) -> Result<Page<DashboardSummary>, CommandError> {
    let mut url = session
        .endpoint
        .directory(&["api", "projects", &project_id, "dashboards"])?;
    add_search(&mut url, search)?;
    page(&session, url, number, |dashboard: ApiDashboard| {
        dashboard.summary(&session, &project_id)
    })
    .await
}

/// Reads a dashboard without the results of its insights, because one response
/// with all of them can be very large. Needs the scope `dashboard:read`.
pub async fn dashboard(
    session: Session,
    project_id: String,
    dashboard_id: String,
) -> Result<Dashboard, CommandError> {
    let mut url = session.endpoint.directory(&[
        "api",
        "projects",
        &project_id,
        "dashboards",
        &dashboard_id,
    ])?;
    url.query_pairs_mut()
        .append_pair("omit_tile_results", "true");
    let dashboard: ApiDashboard = session.get(url).await?.json()?;
    let summary = dashboard.summary(&session, &project_id);
    let tiles = dashboard
        .tiles
        .unwrap_or_default()
        .into_iter()
        .map(|tile| match tile {
            ApiTile {
                insight: Some(insight),
                ..
            } => Tile::Insight {
                insight: insight.summary(&session, &project_id),
            },
            ApiTile {
                text: Some(ApiText { body: Some(text) }),
                ..
            } => Tile::Text { text },
            _ => Tile::Unsupported,
        })
        .collect();

    Ok(Dashboard { summary, tiles })
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok},
    };

    fn posthog<T, F: Future<Output = Result<T, CommandError>>>(
        fixture: &Fixture,
        work: impl FnOnce(Session) -> F,
    ) -> Result<T, CommandError> {
        run(ServiceId::Posthog, fixture, work)
    }

    fn api_insight(name: Value) -> Value {
        json!({
            "id": 5,
            "short_id": "AaVQ8Ijw",
            "name": name,
            "derived_name": "Pageviews",
            "description": "",
            "query": { "kind": "InsightVizNode", "source": { "kind": "TrendsQuery" } },
            "last_modified_at": "2026-12-01T00:00:00Z",
        })
    }

    #[test]
    fn lists_alerts_of_a_project() {
        let fixture = Fixture::new(vec![ok(json!({ "next": null, "results": [
            { "id": "a1", "name": "Signups", "insight_display_name": "Funnel", "enabled": true },
            { "id": "a2", "name": "", "insight_display_name": null },
        ] }))]);

        let page = posthog(&fixture, |session| alerts(session, "7".into(), None)).unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /api/projects/7/alerts/?limit=50&offset=0"]
        );
        assert_eq!(page.items[0].insight_name.as_deref(), Some("Funnel"));
        assert_eq!(
            (page.items[1].name.as_str(), page.items[1].enabled),
            ("a2", false)
        );
    }

    #[test]
    fn lists_organizations_and_projects() {
        let fixture = Fixture::new(vec![
            ok(json!({ "next": null, "results": [{ "id": "o1", "name": "Acme" }] })),
            ok(json!({ "next": "https://x", "results": [{ "id": 7, "name": "Web" }] })),
        ]);

        let organizations = posthog(&fixture, |session| organizations(session, None)).unwrap();
        let projects =
            posthog(&fixture, |session| projects(session, "o1".into(), Some(2))).unwrap();

        assert_eq!(organizations.items[0].name, "Acme");
        assert_eq!(organizations.next_page, None);
        assert_eq!(projects.items[0].id, "7");
        assert_eq!(projects.next_page, Some(3));
        assert_eq!(
            fixture.lines(),
            [
                "GET /api/organizations/?limit=50&offset=0",
                "GET /api/organizations/o1/projects/?limit=50&offset=50",
            ]
        );
    }

    #[test]
    fn lists_saved_insights() {
        let fixture = Fixture::new(vec![ok(json!({
            "next": null,
            "results": [api_insight(json!("Traffic")), api_insight(json!(""))],
        }))]);

        let page = posthog(&fixture, |session| {
            insights(session, "7".into(), Some("a b".into()), None)
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            [
                "GET /api/projects/7/insights/?saved=true&basic=true&order=-last_modified_at&\
                 search=a+b&limit=50&offset=0"
            ]
        );
        assert_eq!(page.items[0].name, "Traffic");
        assert_eq!(page.items[0].kind.as_deref(), Some("TrendsQuery"));
        assert_eq!(page.items[1].name, "Pageviews");
        assert_eq!(
            page.items[0].web_url,
            Some(format!("{}project/7/insights/AaVQ8Ijw", fixture.url))
        );
    }

    #[test]
    fn reads_an_insight_with_a_result() {
        let mut insight_json = api_insight(json!("Traffic"));
        insight_json["last_refresh"] = json!("2026-12-02T00:00:00Z");
        insight_json["result"] = json!([{
            "label": "$pageview",
            "count": 3,
            "data": [1, 2],
            "days": ["2026-12-01", "2026-12-02"],
            "labels": ["1-Dec-2026", "2-Dec-2026"],
        }]);
        let fixture = Fixture::new(vec![ok(insight_json)]);

        let insight = posthog(&fixture, |session| {
            insight(session, "7".into(), "AaVQ8Ijw".into())
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /api/projects/7/insights/AaVQ8Ijw/?refresh=blocking"]
        );
        let json = serde_json::to_value(&insight).unwrap();
        assert_eq!(json["name"], "Traffic");
        assert_eq!(json["calculatedAt"], "2026-12-02T00:00:00Z");
        assert_eq!(
            json["result"],
            json!({
                "type": "series",
                "series": [{
                    "label": "$pageview",
                    "points": [
                        { "label": "2026-12-01", "value": 1.0 },
                        { "label": "2026-12-02", "value": 2.0 },
                    ],
                    "total": 3.0,
                }],
            })
        );
        // The cache must read what the app writes.
        assert_eq!(serde_json::from_value::<Insight>(json).unwrap(), insight);
    }

    #[test]
    fn normalizes_the_other_result_forms() {
        let step = |order: u64, name: &str, count: u64, breakdown: Value| {
            json!({
                "order": order,
                "name": name,
                "custom_name": null,
                "count": count,
                "breakdown_value": breakdown,
            })
        };
        let InsightResult::Funnel { groups } = insight_result(
            &json!([
                step(0, "Visit", 9, json!(null)),
                step(1, "Pay", 3, json!(null))
            ]),
            None,
        ) else {
            panic!("not a funnel");
        };
        assert_eq!(groups.len(), 1);
        assert_eq!(
            (groups[0].steps[1].name.as_str(), groups[0].steps[1].count),
            ("Pay", 3.0)
        );

        let InsightResult::Funnel { groups } = insight_result(
            &json!([
                [step(0, "Visit", 9, json!(["KR", 1]))],
                [step(0, "Visit", 8, json!("US"))],
            ]),
            None,
        ) else {
            panic!("not a funnel");
        };
        assert_eq!(groups[0].breakdown.as_deref(), Some("KR, 1"));
        assert_eq!(groups[1].breakdown.as_deref(), Some("US"));

        let rows = vec![json!(["a", 1]); MAX_ROWS + 1];
        let InsightResult::Table { columns, rows } =
            insight_result(&json!(rows), Some(vec!["x".into(), "y".into()]))
        else {
            panic!("not a table");
        };
        assert_eq!((columns.len(), rows.len()), (2, MAX_ROWS));

        for unknown in [
            json!(null),
            json!([]),
            json!({ "bins": [] }),
            json!([{ "a": 1 }]),
        ] {
            assert_eq!(insight_result(&unknown, None), InsightResult::Unsupported);
        }
    }

    #[test]
    fn reads_a_dashboard_without_results() {
        let fixture = Fixture::new(vec![
            ok(json!({ "next": null, "results": [{ "id": 3, "name": "Main", "pinned": true }] })),
            ok(json!({
                "id": 3,
                "name": null,
                "description": "All",
                "tiles": [
                    { "id": 1, "insight": api_insight(json!("Traffic")), "text": null },
                    { "id": 2, "insight": null, "text": { "body": "# Notes" } },
                    { "id": 4 },
                ],
            })),
        ]);

        let list = posthog(&fixture, |session| {
            dashboards(session, "7".into(), None, None)
        })
        .unwrap();
        let dashboard = posthog(&fixture, |session| {
            dashboard(session, "7".into(), "3".into())
        })
        .unwrap();

        assert!(list.items[0].pinned);
        assert_eq!(dashboard.summary.name, "3");
        assert!(
            matches!(&dashboard.tiles[0], Tile::Insight { insight } if insight.name == "Traffic")
        );
        assert_eq!(
            dashboard.tiles[1],
            Tile::Text {
                text: "# Notes".into()
            }
        );
        assert_eq!(dashboard.tiles[2], Tile::Unsupported);
        assert_eq!(
            fixture.lines(),
            [
                "GET /api/projects/7/dashboards/?limit=50&offset=0",
                "GET /api/projects/7/dashboards/3/?omit_tile_results=true",
            ]
        );
    }
}
