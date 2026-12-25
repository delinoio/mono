// SPDX-License-Identifier: Apache-2.0

//! The work that a check request starts: read a service and find what is new
//! since the last check. It needs neither the frontend nor a window.

use serde_json::json;
use uuid::Uuid;

use super::{
    message::clean,
    state::{Baseline, NotificationTexts, Previous, SitemapCounts},
};
use crate::{
    core::{Core, ServiceData, Target},
    error::{CommandError, ErrorCode},
    operation::Operation,
    service::ServiceId,
    services::{
        search_console::{self, SitePermission, Sitemap},
        supabase::{self, Project, ProjectStatus},
    },
};

/// What a check found. The names come from the service.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Problem {
    pub kind: ProblemKind,
    /// The URL of the sitemap or the name of the project.
    pub resource: String,
    /// What the new baseline replaced.
    pub previous: Previous,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ProblemKind {
    SitemapErrors,
    SitemapWarnings,
    ProjectHealthy,
    ProjectUnhealthy,
    ProjectInactive,
    ProjectFailed,
    ProjectRemoved,
}

impl ProblemKind {
    pub fn text(self, texts: &NotificationTexts) -> &str {
        match self {
            Self::SitemapErrors => &texts.sitemap_errors,
            Self::SitemapWarnings => &texts.sitemap_warnings,
            Self::ProjectHealthy => &texts.project_healthy,
            Self::ProjectUnhealthy => &texts.project_unhealthy,
            Self::ProjectInactive => &texts.project_inactive,
            Self::ProjectFailed => &texts.project_failed,
            Self::ProjectRemoved => &texts.project_removed,
        }
    }

    /// `None` for a status that a project has only for a short time, and for a
    /// status that this app version does not know.
    fn of_project(status: ProjectStatus) -> Option<Self> {
        match status {
            ProjectStatus::Healthy => Some(Self::ProjectHealthy),
            ProjectStatus::Unhealthy => Some(Self::ProjectUnhealthy),
            ProjectStatus::Inactive => Some(Self::ProjectInactive),
            ProjectStatus::Failed => Some(Self::ProjectFailed),
            ProjectStatus::Removed => Some(Self::ProjectRemoved),
            ProjectStatus::Changing | ProjectStatus::Unknown => None,
        }
    }
}

/// The result of one check.
pub struct Checked {
    pub problems: Vec<Problem>,
    /// The state that the next check compares with. It keeps the old state of
    /// everything that the app could not read.
    pub baseline: Baseline,
    /// The first failure. The other parts of the result are still useful.
    pub failure: Option<CommandError>,
}

/// Reads the service of a connection.
///
/// Something that no previous check saw is a problem only inside a known site.
/// The first check therefore reports nothing, and neither does another account.
pub async fn check(
    core: &Core,
    connection_id: Uuid,
    service_id: ServiceId,
    last: Option<Baseline>,
) -> Result<Checked, CommandError> {
    let last = last.unwrap_or_default();
    match service_id {
        ServiceId::SearchConsole => check_sitemaps(core, connection_id, last).await,
        ServiceId::Supabase => check_projects(core, connection_id, last).await,
        _ => Err(ErrorCode::WrongService.into()),
    }
}

/// Data from the cache is not a new result.
fn current<T>(data: ServiceData<T>) -> Result<T, CommandError> {
    match (data.failure, data.data) {
        (Some(failure), _) => Err(failure),
        (None, Some(data)) => Ok(data),
        (None, None) => Err(ErrorCode::Internal.into()),
    }
}

async fn check_sitemaps(
    core: &Core,
    connection_id: Uuid,
    mut last: Baseline,
) -> Result<Checked, CommandError> {
    let target = |operation| Target {
        operation,
        connection_id,
        services: search_console::SERVICES,
    };
    // The arguments are the same as those of the commands, so that the
    // frontend shows this result when it cannot reach the service later.
    let sites = current(
        core.read(
            target(Operation::SearchConsoleSitesList),
            json!([]),
            search_console::sites,
        )
        .await?,
    )?;

    let mut checked = Checked {
        problems: Vec::new(),
        baseline: Baseline::default(),
        failure: None,
    };
    // Another request would only extend the limit. The first failure can have
    // another cause.
    let mut limited = None;
    for site in sites {
        if site.permission == SitePermission::Unverified {
            continue;
        }
        let old = last.sites.remove(&site.id);
        let sitemaps = match limited {
            Some(failure) => Err(failure),
            None => {
                let id = site.id.clone();
                core.read(
                    target(Operation::SearchConsoleSitemapsList),
                    json!([site.id]),
                    |session| search_console::sitemaps(session, id),
                )
                .await
                .and_then(current)
            }
        };
        match sitemaps {
            Ok(sitemaps) => {
                let counts = |sitemap: &Sitemap| SitemapCounts {
                    errors: sitemap.errors.unwrap_or(0),
                    warnings: sitemap.warnings.unwrap_or(0),
                };
                if let Some(old) = &old {
                    for sitemap in &sitemaps {
                        let before = old.get(&sitemap.url).copied().unwrap_or_default();
                        let now = counts(sitemap);
                        let mut report = |kind, previous| {
                            checked.problems.push(Problem {
                                kind,
                                resource: clean(&sitemap.url),
                                previous,
                            });
                        };
                        let (site, url) = (&site.id, &sitemap.url);
                        if now.errors > before.errors {
                            report(
                                ProblemKind::SitemapErrors,
                                Previous::SitemapErrors {
                                    site: site.clone(),
                                    url: url.clone(),
                                    count: before.errors,
                                },
                            );
                        }
                        if now.warnings > before.warnings {
                            report(
                                ProblemKind::SitemapWarnings,
                                Previous::SitemapWarnings {
                                    site: site.clone(),
                                    url: url.clone(),
                                    count: before.warnings,
                                },
                            );
                        }
                    }
                }
                let sitemaps = sitemaps
                    .iter()
                    .map(|sitemap| (sitemap.url.clone(), counts(sitemap)))
                    .collect();
                checked.baseline.sites.insert(site.id, sitemaps);
            }
            Err(failure) => {
                if failure.code == ErrorCode::RateLimited {
                    limited = Some(failure);
                }
                checked.failure.get_or_insert(failure);
                if let Some(old) = old {
                    checked.baseline.sites.insert(site.id, old);
                }
            }
        }
    }
    Ok(checked)
}

async fn check_projects(
    core: &Core,
    connection_id: Uuid,
    last: Baseline,
) -> Result<Checked, CommandError> {
    let target = Target {
        operation: Operation::SupabaseProjectsList,
        connection_id,
        services: supabase::SERVICES,
    };
    let projects = current(core.read(target, json!([]), supabase::projects).await?)?;

    let mut checked = Checked {
        problems: Vec::new(),
        baseline: Baseline::default(),
        failure: None,
    };
    for Project {
        id, name, status, ..
    } in projects
    {
        let old = last.projects.get(&id).copied();
        let kind = ProblemKind::of_project(status);
        if let (Some(old), Some(kind)) = (old, kind)
            && old != status
        {
            checked.problems.push(Problem {
                kind,
                resource: clean(&name),
                previous: Previous::Project {
                    id: id.clone(),
                    status: old,
                },
            });
        }
        if let Some(settled) = kind.map(|_| status).or(old) {
            checked.baseline.projects.insert(id, settled);
        }
    }
    Ok(checked)
}
