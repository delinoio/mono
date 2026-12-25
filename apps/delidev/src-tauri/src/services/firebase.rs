// SPDX-License-Identifier: Apache-2.0

//! Projects and apps of Firebase. Every request needs the scope
//! `firebase.readonly`.
//!
//! <https://firebase.google.com/docs/reference/firebase-management/rest>

use serde::{Deserialize, Serialize};
use url::Url;

use crate::{
    core::Session,
    error::{CommandError, Field},
    service::ServiceId,
};

pub const SERVICES: &[ServiceId] = &[ServiceId::Firebase];

/// The largest page that the API returns.
const PAGE_SIZE: &str = "100";
const CONSOLE: &str = "https://console.firebase.google.com/project";

/// One page of a list. Google uses tokens instead of page numbers.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct TokenPage<T> {
    pub items: Vec<T>,
    /// `null` on the last page.
    pub next_page_token: Option<String>,
}

fn add_page(url: &mut Url, page_token: Option<String>) {
    url.query_pairs_mut().append_pair("pageSize", PAGE_SIZE);
    if let Some(token) = page_token {
        url.query_pairs_mut().append_pair("pageToken", &token);
    }
}

fn not_empty(text: Option<String>) -> Option<String> {
    text.filter(|text| !text.is_empty())
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Project {
    /// The project ID, which `firebase_apps_list` takes.
    pub id: String,
    pub name: String,
    pub web_url: Option<String>,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct ApiProjects {
    results: Vec<ApiProject>,
    next_page_token: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiProject {
    project_id: String,
    display_name: Option<String>,
}

fn console_url(project_id: &str) -> Option<String> {
    let mut url = Url::parse(CONSOLE).ok()?;
    url.path_segments_mut().ok()?.push(project_id);
    Some(url.into())
}

pub async fn projects(
    session: Session,
    page_token: Option<String>,
) -> Result<TokenPage<Project>, CommandError> {
    let mut url = session.endpoint.path(&["v1beta1", "projects"])?;
    add_page(&mut url, page_token);
    let response: ApiProjects = session.get(url).await?.json()?;
    Ok(TokenPage {
        items: response
            .results
            .into_iter()
            .map(|project| Project {
                web_url: console_url(&project.project_id),
                name: not_empty(project.display_name).unwrap_or_else(|| project.project_id.clone()),
                id: project.project_id,
            })
            .collect(),
        next_page_token: not_empty(response.next_page_token),
    })
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum AppPlatform {
    #[serde(alias = "IOS")]
    Ios,
    #[serde(alias = "ANDROID")]
    Android,
    #[serde(alias = "WEB")]
    Web,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct App {
    pub id: String,
    pub name: String,
    pub platform: AppPlatform,
    /// The bundle ID of an iOS app or the package name of an Android app.
    pub namespace: Option<String>,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct ApiApps {
    apps: Vec<ApiApp>,
    next_page_token: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApiApp {
    app_id: String,
    display_name: Option<String>,
    platform: AppPlatform,
    namespace: Option<String>,
}

pub async fn apps(
    session: Session,
    project_id: String,
    page_token: Option<String>,
) -> Result<TokenPage<App>, CommandError> {
    // The ID and the method are one path segment, so a colon in the ID could
    // select another method. No project ID that Google creates now has one.
    let usable = project_id
        .bytes()
        .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-');
    if project_id.is_empty() || !usable {
        return Err(CommandError::invalid(Field::Resource));
    }
    let mut url =
        session
            .endpoint
            .path(&["v1beta1", "projects", &format!("{project_id}:searchApps")])?;
    add_page(&mut url, page_token);
    let response: ApiApps = session.get(url).await?.json()?;
    Ok(TokenPage {
        items: response
            .apps
            .into_iter()
            .map(|app| App {
                name: not_empty(app.display_name)
                    .or_else(|| not_empty(app.namespace.clone()))
                    .unwrap_or_else(|| app.app_id.clone()),
                // A web app has a generated value here that tells users
                // nothing.
                namespace: not_empty(app.namespace).filter(|_| app.platform != AppPlatform::Web),
                id: app.app_id,
                platform: app.platform,
            })
            .collect(),
        next_page_token: not_empty(response.next_page_token),
    })
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::{
        core::testing::run,
        http::testing::{Fixture, ok},
    };

    #[test]
    fn lists_projects_page_by_page() {
        let fixture = Fixture::new(vec![
            ok(json!({
                "results": [
                    { "projectId": "shop-1", "projectNumber": "1", "displayName": "Shop" },
                    { "projectId": "shop-2", "projectNumber": "2" },
                ],
                "nextPageToken": "next",
            })),
            ok(json!({})),
        ]);

        let first = run(ServiceId::Firebase, &fixture, |session| {
            projects(session, None)
        })
        .unwrap();
        let last = run(ServiceId::Firebase, &fixture, |session| {
            projects(session, first.next_page_token.clone())
        })
        .unwrap();

        assert_eq!(first.items[0].name, "Shop");
        assert_eq!(first.items[1].name, "shop-2");
        assert_eq!(
            first.items[0].web_url.as_deref(),
            Some("https://console.firebase.google.com/project/shop-1")
        );
        assert!(last.items.is_empty());
        assert_eq!(last.next_page_token, None);
        assert_eq!(
            fixture.lines(),
            [
                "GET /v1beta1/projects?pageSize=100",
                "GET /v1beta1/projects?pageSize=100&pageToken=next",
            ]
        );
    }

    #[test]
    fn lists_apps_of_every_platform() {
        let fixture = Fixture::new(vec![ok(json!({ "apps": [
            { "appId": "1:1:ios:a", "displayName": "Shop", "platform": "IOS", "namespace": "com.shop" },
            { "appId": "1:1:android:b", "platform": "ANDROID", "namespace": "com.shop" },
            { "appId": "1:1:web:c", "displayName": "Site", "platform": "WEB", "namespace": "x1" },
        ] }))]);

        let page = run(ServiceId::Firebase, &fixture, |session| {
            apps(session, "shop-1".into(), None)
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            ["GET /v1beta1/projects/shop-1:searchApps?pageSize=100"]
        );
        assert_eq!(page.items[0].platform, AppPlatform::Ios);
        assert_eq!(page.items[1].name, "com.shop");
        assert_eq!(page.items[2].namespace, None);
    }

    #[test]
    fn a_project_id_cannot_select_another_method() {
        let fixture = Fixture::new(vec![]);

        for id in ["", "x:remove", "x/y", "x?y"] {
            let result = run(ServiceId::Firebase, &fixture, |session| {
                apps(session, id.into(), None)
            });
            assert_eq!(result, Err(CommandError::invalid(Field::Resource)));
        }
    }
}
