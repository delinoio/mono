// SPDX-License-Identifier: Apache-2.0

//! Projects of Supabase and their health.
//!
//! <https://supabase.com/docs/reference/api/introduction>

use serde::{Deserialize, Serialize};
use url::Url;

use crate::{core::Session, error::CommandError, service::ServiceId};

pub const SERVICES: &[ServiceId] = &[ServiceId::Supabase];

const DASHBOARD: &str = "https://supabase.com/dashboard/project";
/// Components that `project_health` checks.
const COMPONENTS: &str = "auth,db,pooler,realtime,rest,storage";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum ProjectStatus {
    #[serde(alias = "ACTIVE_HEALTHY")]
    Healthy,
    #[serde(alias = "ACTIVE_UNHEALTHY")]
    Unhealthy,
    /// The project is paused.
    #[serde(alias = "INACTIVE")]
    Inactive,
    /// The project changes its state, for example during a restart or upgrade.
    #[serde(
        alias = "COMING_UP",
        alias = "GOING_DOWN",
        alias = "PAUSING",
        alias = "PROMOTING",
        alias = "RESIZING",
        alias = "RESTARTING",
        alias = "RESTORING",
        alias = "RIGHTSIZING",
        alias = "UPGRADING"
    )]
    Changing,
    #[serde(
        alias = "INIT_FAILED",
        alias = "PAUSE_FAILED",
        alias = "RESTORE_FAILED"
    )]
    Failed,
    #[serde(alias = "REMOVED")]
    Removed,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Project {
    /// The project ref, which `supabase_project_health_read` takes.
    pub id: String,
    pub name: String,
    /// The slug of the organization.
    pub organization: Option<String>,
    pub region: Option<String>,
    pub status: ProjectStatus,
    pub created_at: Option<String>,
    pub web_url: Option<String>,
}

#[derive(Deserialize)]
struct ApiProject {
    r#ref: String,
    name: String,
    organization_slug: Option<String>,
    region: Option<String>,
    status: ProjectStatus,
    created_at: Option<String>,
}

fn dashboard_url(project_ref: &str) -> Option<String> {
    let mut url = Url::parse(DASHBOARD).ok()?;
    url.path_segments_mut().ok()?.push(project_ref);
    Some(url.into())
}

/// Needs the read access `Projects (account-wide)` or `Organization projects`
/// of a scoped token.
pub async fn projects(session: Session) -> Result<Vec<Project>, CommandError> {
    let url = session.endpoint.path(&["v1", "projects"])?;
    let projects: Vec<ApiProject> = session.get(url).await?.json()?;
    Ok(projects
        .into_iter()
        .map(|project| Project {
            web_url: dashboard_url(&project.r#ref),
            id: project.r#ref,
            name: project.name,
            organization: project.organization_slug,
            region: project.region,
            status: project.status,
            created_at: project.created_at,
        })
        .collect())
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum ComponentStatus {
    #[serde(alias = "ACTIVE_HEALTHY")]
    Healthy,
    #[serde(alias = "COMING_UP")]
    Starting,
    #[serde(alias = "UNHEALTHY")]
    Unhealthy,
    #[serde(other)]
    Unknown,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Component {
    /// For example `auth` or `db`.
    pub name: String,
    pub status: ComponentStatus,
    /// Text of the service about the failure.
    pub error: Option<String>,
}

/// Needs the read access `Project settings` of a scoped token.
pub async fn project_health(
    session: Session,
    project_id: String,
) -> Result<Vec<Component>, CommandError> {
    let mut url = session
        .endpoint
        .path(&["v1", "projects", &project_id, "health"])?;
    url.query_pairs_mut().append_pair("services", COMPONENTS);
    session.get(url).await?.json()
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::{
        core::testing::run,
        error::ErrorCode,
        http::testing::{Fixture, ok, respond},
    };

    #[test]
    fn lists_projects_with_their_status() {
        let project = |status: &str| {
            json!({
                "id": "legacy",
                "ref": "abcdefgh",
                "name": "Shop",
                "organization_id": "legacy",
                "organization_slug": "acme",
                "region": "ap-northeast-2",
                "created_at": "2026-12-01T00:00:00Z",
                "status": status,
                "database": { "host": "db.example.test" },
            })
        };
        let fixture = Fixture::new(vec![ok(json!([
            project("ACTIVE_HEALTHY"),
            project("INACTIVE"),
            project("RESTARTING"),
            project("RESTORE_FAILED"),
            project("SOMETHING_NEW"),
        ]))]);

        let projects = run(ServiceId::Supabase, &fixture, projects).unwrap();

        assert_eq!(fixture.lines(), ["GET /v1/projects"]);
        assert_eq!(projects[0].id, "abcdefgh");
        assert_eq!(
            projects[0].web_url.as_deref(),
            Some("https://supabase.com/dashboard/project/abcdefgh")
        );
        let statuses: Vec<_> = projects.iter().map(|project| project.status).collect();
        assert_eq!(
            statuses,
            [
                ProjectStatus::Healthy,
                ProjectStatus::Inactive,
                ProjectStatus::Changing,
                ProjectStatus::Failed,
                ProjectStatus::Unknown,
            ]
        );
    }

    #[test]
    fn reads_the_health_of_each_component() {
        let fixture = Fixture::new(vec![ok(json!([
            { "name": "auth", "healthy": true, "status": "ACTIVE_HEALTHY", "info": {} },
            { "name": "db", "healthy": false, "status": "UNHEALTHY", "error": "no connection" },
        ]))]);

        let health = run(ServiceId::Supabase, &fixture, |session| {
            project_health(session, "abcdefgh".into())
        })
        .unwrap();

        assert_eq!(
            fixture.lines(),
            [
                "GET /v1/projects/abcdefgh/health?services=auth%2Cdb%2Cpooler%2Crealtime%2Crest%\
                 2Cstorage"
            ]
        );
        assert_eq!(health[0].status, ComponentStatus::Healthy);
        assert_eq!(health[1].status, ComponentStatus::Unhealthy);
        assert_eq!(health[1].error.as_deref(), Some("no connection"));
    }

    #[test]
    fn reports_the_documented_rate_limit() {
        let fixture = Fixture::new(vec![respond(429, &["X-RateLimit-Reset: 12"], "{}")]);

        let error = run(ServiceId::Supabase, &fixture, projects).unwrap_err();

        assert_eq!(error.code, ErrorCode::RateLimited);
        assert_eq!(error.retry_after_ms, Some(12_000));
    }
}
