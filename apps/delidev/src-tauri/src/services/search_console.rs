// SPDX-License-Identifier: Apache-2.0

//! Search performance and sitemaps of Google Search Console. Every request
//! needs the scope `webmasters.readonly`.
//!
//! <https://developers.google.com/webmaster-tools/v1/api_reference_index>

use reqwest::Method;
use serde::{Deserialize, Serialize};
use serde_json::json;
use url::Url;

use super::{lenient_count, web_url};
use crate::{
    core::Session,
    error::{CommandError, Field},
    service::ServiceId,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::SearchConsole];

const MAX_ROWS: u32 = 1000;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum SitePermission {
    #[serde(alias = "siteOwner", alias = "SITE_OWNER")]
    Owner,
    #[serde(alias = "siteFullUser", alias = "SITE_FULL_USER")]
    Full,
    #[serde(alias = "siteRestrictedUser", alias = "SITE_RESTRICTED_USER")]
    Restricted,
    /// The user did not verify the site, so its data is not available.
    #[serde(alias = "siteUnverifiedUser", alias = "SITE_UNVERIFIED_USER")]
    Unverified,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Site {
    /// A URL such as `https://example.com/`, or a domain such as
    /// `sc-domain:example.com`. The other commands take this value.
    #[serde(alias = "siteUrl")]
    pub id: String,
    #[serde(alias = "permissionLevel")]
    pub permission: SitePermission,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct ApiSites {
    site_entry: Vec<Site>,
}

fn site_url(session: &Session, segments: &[&str]) -> Result<Url, CommandError> {
    session
        .endpoint
        .path(&[&["webmasters", "v3", "sites"], segments].concat())
}

pub async fn sites(session: Session) -> Result<Vec<Site>, CommandError> {
    let url = site_url(&session, &[])?;
    Ok(session.get(url).await?.json::<ApiSites>()?.site_entry)
}

/// How to group the search performance. Without a dimension, the result has one
/// row with the totals.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Dimension {
    Date,
    Query,
    Page,
    Country,
    Device,
}

/// Arguments of `search_console_performance_read`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PerformanceInput {
    /// First day as `YYYY-MM-DD` in Pacific Time.
    pub start_date: String,
    /// Last day as `YYYY-MM-DD` in Pacific Time.
    pub end_date: String,
    #[serde(default)]
    pub dimension: Option<Dimension>,
    #[serde(default = "default_rows")]
    pub limit: u32,
}

fn default_rows() -> u32 {
    100
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PerformanceRow {
    /// The value of the dimension, or `null` for the totals.
    pub key: Option<String>,
    pub clicks: f64,
    pub impressions: f64,
    /// Clicks divided by impressions, from 0 to 1.
    pub ctr: f64,
    /// Average position. The first position is 1.
    pub position: f64,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct ApiPerformance {
    rows: Vec<ApiRow>,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct ApiRow {
    keys: Vec<String>,
    clicks: f64,
    impressions: f64,
    ctr: f64,
    position: f64,
}

fn is_date(text: &str) -> bool {
    text.len() == 10
        && text.bytes().enumerate().all(|(index, byte)| match index {
            4 | 7 => byte == b'-',
            _ => byte.is_ascii_digit(),
        })
}

pub async fn performance(
    session: Session,
    site_id: String,
    input: PerformanceInput,
) -> Result<Vec<PerformanceRow>, CommandError> {
    // The date format has the same order as the text.
    if !is_date(&input.start_date)
        || !is_date(&input.end_date)
        || input.start_date > input.end_date
        || !(1..=MAX_ROWS).contains(&input.limit)
    {
        return Err(CommandError::invalid(Field::Query));
    }
    let url = site_url(&session, &[&site_id, "searchAnalytics", "query"])?;
    let dimensions: Vec<_> = input.dimension.into_iter().collect();
    let body = json!({
        "startDate": input.start_date,
        "endDate": input.end_date,
        "dimensions": dimensions,
        "rowLimit": input.limit,
    });
    // This request reads data, although Google uses `POST` for it.
    let response: ApiPerformance = session.send(Method::POST, url, Some(body)).await?.json()?;
    Ok(response
        .rows
        .into_iter()
        .map(|row| PerformanceRow {
            key: row.keys.into_iter().next(),
            clicks: row.clicks,
            impressions: row.impressions,
            ctr: row.ctr,
            position: row.position,
        })
        .collect())
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Sitemap {
    pub url: String,
    pub web_url: Option<String>,
    pub submitted_at: Option<String>,
    pub downloaded_at: Option<String>,
    /// Google has not processed the sitemap yet.
    pub pending: bool,
    pub is_index: bool,
    pub errors: Option<u64>,
    pub warnings: Option<u64>,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct ApiSitemaps {
    sitemap: Vec<ApiSitemap>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiSitemap {
    path: String,
    last_submitted: Option<String>,
    last_downloaded: Option<String>,
    #[serde(default)]
    is_pending: bool,
    #[serde(default)]
    is_sitemaps_index: bool,
    #[serde(default, deserialize_with = "lenient_count")]
    errors: Option<u64>,
    #[serde(default, deserialize_with = "lenient_count")]
    warnings: Option<u64>,
}

pub async fn sitemaps(session: Session, site_id: String) -> Result<Vec<Sitemap>, CommandError> {
    let url = site_url(&session, &[&site_id, "sitemaps"])?;
    let response: ApiSitemaps = session.get(url).await?.json()?;
    Ok(response
        .sitemap
        .into_iter()
        .map(|sitemap| Sitemap {
            web_url: web_url(Some(sitemap.path.clone())),
            url: sitemap.path,
            submitted_at: sitemap.last_submitted,
            downloaded_at: sitemap.last_downloaded,
            pending: sitemap.is_pending,
            is_index: sitemap.is_sitemaps_index,
            errors: sitemap.errors,
            warnings: sitemap.warnings,
        })
        .collect())
}

#[cfg(test)]
mod tests {
    use serde_json::Value;

    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok},
    };

    fn input(value: Value) -> PerformanceInput {
        serde_json::from_value(value).unwrap()
    }

    #[test]
    fn lists_sites_also_when_there_are_none() {
        let fixture = Fixture::new(vec![
            ok(json!({ "siteEntry": [
                { "siteUrl": "https://example.com/", "permissionLevel": "siteOwner" },
                { "siteUrl": "sc-domain:example.com", "permissionLevel": "SITE_UNVERIFIED_USER" },
            ] })),
            ok(json!({})),
        ]);

        let listed = run(ServiceId::SearchConsole, &fixture, sites).unwrap();
        let empty = run(ServiceId::SearchConsole, &fixture, sites).unwrap();

        assert_eq!(fixture.lines()[0], "GET /webmasters/v3/sites");
        assert_eq!(listed[0].permission, SitePermission::Owner);
        assert_eq!(listed[1].id, "sc-domain:example.com");
        assert_eq!(listed[1].permission, SitePermission::Unverified);
        assert!(empty.is_empty());
    }

    #[test]
    fn reads_the_performance_of_one_dimension() {
        let fixture = Fixture::new(vec![ok(json!({ "rows": [
            { "keys": ["delidev"], "clicks": 3, "impressions": 10, "ctr": 0.3, "position": 1.5 },
            { "clicks": 1 },
        ] }))]);
        let query = input(json!({
            "startDate": "2026-11-01",
            "endDate": "2026-11-28",
            "dimension": "query",
        }));

        let rows = run(ServiceId::SearchConsole, &fixture, |session| {
            performance(session, "https://example.com/".into(), query)
        })
        .unwrap();

        let request = fixture.received().remove(0);
        assert_eq!(
            request.line,
            "POST /webmasters/v3/sites/https:%2F%2Fexample.com%2F/searchAnalytics/query"
        );
        assert_eq!(
            serde_json::from_str::<Value>(&request.body).unwrap(),
            json!({
                "startDate": "2026-11-01",
                "endDate": "2026-11-28",
                "dimensions": ["query"],
                "rowLimit": 100,
            })
        );
        assert_eq!(rows[0].key.as_deref(), Some("delidev"));
        assert_eq!(rows[0].ctr, 0.3);
        assert_eq!(rows[1].key, None);
    }

    #[test]
    fn rejects_unusable_queries() {
        let fixture = Fixture::new(vec![]);

        for value in [
            json!({ "startDate": "2026-11-01", "endDate": "2026-10-01" }),
            json!({ "startDate": "yesterday", "endDate": "2026-11-01" }),
            json!({ "startDate": "2026-11-01", "endDate": "2026-11-01", "limit": 0 }),
            json!({ "startDate": "2026-11-01", "endDate": "2026-11-01", "limit": 1001 }),
        ] {
            let result = run(ServiceId::SearchConsole, &fixture, |session| {
                performance(session, "sc-domain:example.com".into(), input(value))
            });
            assert_eq!(result, Err(CommandError::invalid(Field::Query)));
        }
    }

    #[test]
    fn lists_sitemaps_with_their_problems() {
        let fixture = Fixture::new(vec![ok(json!({ "sitemap": [{
            "path": "https://example.com/sitemap.xml",
            "lastSubmitted": "2026-11-01T00:00:00Z",
            "isPending": false,
            "isSitemapsIndex": true,
            "errors": "2",
            "warnings": "0",
        }] }))]);

        let sitemaps = run(ServiceId::SearchConsole, &fixture, |session| {
            sitemaps(session, "sc-domain:example.com".into())
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /webmasters/v3/sites/sc-domain:example.com/sitemaps"]
        );
        assert_eq!(
            (sitemaps[0].errors, sitemaps[0].warnings),
            (Some(2), Some(0))
        );
        assert!(sitemaps[0].is_index);
    }
}
