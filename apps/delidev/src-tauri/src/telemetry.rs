// SPDX-License-Identifier: Apache-2.0

//! Product analytics and error reports.
//!
//! The app sends nothing before the user selects it, and nothing at all in a
//! build without the project token or the DSN. The types of this module are
//! the complete content of an event: they have no field for a text that can
//! come from a service or from the user.
//!
//! - <https://posthog.com/docs/api/capture>
//! - <https://develop.sentry.dev/sdk/data-model/envelopes/>

use std::{
    collections::HashSet,
    fs, io,
    path::PathBuf,
    sync::{Arc, Mutex, MutexGuard, PoisonError},
    time::{Instant, SystemTime},
};

use reqwest::Method;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use time::{OffsetDateTime, format_description::well_known::Rfc3339};
use url::Url;
use uuid::Uuid;

use crate::{
    app_info::AppInfo,
    error::{CommandError, ErrorCode, Field},
    http::{Body, Endpoint, HttpClient, Request},
    operation::{Operation, log_result},
    service::ServiceId,
    vault::{create_private_directory, lock_private_file, write_private_file},
};

const CHOICES_FILE: &str = "telemetry.json";
const LOCK_FILE: &str = "telemetry.lock";
/// A defect can repeat for each render, so a process sends only a few reports.
const MAX_REPORTS: usize = 10;
const MAX_FRAMES: usize = 50;
const MAX_NAME_LENGTH: usize = 200;

/// What the user allows. Nothing is allowed before an answer.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Choices {
    pub analytics: bool,
    pub error_reports: bool,
}

/// A change of the choices. An absent field stays unchanged, so that a frontend
/// with an old state cannot turn something on again.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ChoiceChanges {
    pub analytics: Option<bool>,
    pub error_reports: Option<bool>,
}

/// The result of the commands.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TelemetryStatus {
    /// `false` until the user answered on this device.
    pub answered: bool,
    #[serde(flatten)]
    pub choices: Choices,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Stored {
    #[serde(flatten)]
    choices: Choices,
    /// Groups the analytics events of this installation. It exists only while
    /// the user allows analytics, so a new choice starts with a new ID.
    installation_id: Option<Uuid>,
}

/// Something that the user did in the app.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(
    tag = "name",
    rename_all = "kebab-case",
    rename_all_fields = "camelCase",
    deny_unknown_fields
)]
pub enum UsageEvent {
    AppStarted,
    ConnectionAdded { service_id: ServiceId },
    ConnectionOpened { service_id: ServiceId },
    NotificationsEnabled { service_id: ServiceId },
    SyncEnabled,
}

impl UsageEvent {
    const fn name(self) -> &'static str {
        match self {
            Self::AppStarted => "app_started",
            Self::ConnectionAdded { .. } => "connection_added",
            Self::ConnectionOpened { .. } => "connection_opened",
            Self::NotificationsEnabled { .. } => "notifications_enabled",
            Self::SyncEnabled => "sync_enabled",
        }
    }

    const fn service_id(self) -> Option<ServiceId> {
        match self {
            Self::ConnectionAdded { service_id }
            | Self::ConnectionOpened { service_id }
            | Self::NotificationsEnabled { service_id } => Some(service_id),
            Self::AppStarted | Self::SyncEnabled => None,
        }
    }
}

/// A defect of the frontend. It has no message, because a message can contain
/// data of a service.
#[derive(Debug, Clone, PartialEq, Eq, Hash, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct FrontendError {
    /// The class, for example `TypeError`.
    pub name: String,
    /// The newest frame comes first, as in a browser.
    pub frames: Vec<Frame>,
}

#[derive(Debug, Clone, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Frame {
    /// The file name without its directory or origin.
    pub file: String,
    pub function: Option<String>,
    pub line: u32,
    pub column: u32,
}

impl FrontendError {
    /// Accepts only values that look like code, so that a mistake in the
    /// frontend cannot send another text.
    fn validate(&self) -> Result<(), CommandError> {
        let is_code = |text: &str| {
            !text.is_empty()
                && text.len() <= MAX_NAME_LENGTH
                && text
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || "_$.-<>".contains(c))
        };
        let frame =
            |frame: &Frame| is_code(&frame.file) && frame.function.as_deref().is_none_or(is_code);
        if is_code(&self.name) && self.frames.len() <= MAX_FRAMES && self.frames.iter().all(frame) {
            Ok(())
        } else {
            Err(CommandError::invalid(Field::Resource))
        }
    }
}

/// Where the events go. The build receives both values, which are public.
#[derive(Debug, Clone, Default)]
pub struct Destinations {
    posthog: Option<(Endpoint, String)>,
    glitchtip: Option<Url>,
}

impl Destinations {
    pub fn from_build() -> Self {
        Self::new(
            option_env!("DELIDEV_POSTHOG_PROJECT_TOKEN"),
            option_env!("DELIDEV_POSTHOG_HOST"),
            option_env!("DELIDEV_SENTRY_DSN"),
        )
    }

    fn new(token: Option<&str>, host: Option<&str>, dsn: Option<&str>) -> Self {
        let set = |value: Option<&str>| value.filter(|text| !text.is_empty()).map(str::to_owned);
        let host = set(host).unwrap_or_else(|| "https://us.i.posthog.com".to_owned());
        Self {
            posthog: set(token).and_then(|token| {
                let url = Url::parse(&host)
                    .ok()
                    .filter(|url| url.scheme() == "https")?;
                let endpoint = Endpoint {
                    url,
                    allow_http: false,
                };
                Some((endpoint, token))
            }),
            glitchtip: set(dsn).as_deref().and_then(envelope_url),
        }
    }
}

/// Turns `https://<key>@<host>/<project>` into the address for envelopes.
fn envelope_url(dsn: &str) -> Option<Url> {
    let mut url = Url::parse(dsn).ok()?;
    let key = url.username().to_owned();
    if key.is_empty() || url.scheme() != "https" {
        return None;
    }
    let (prefix, project) = url.path().trim_end_matches('/').rsplit_once('/')?;
    if project.is_empty() {
        return None;
    }
    let path = format!("{prefix}/api/{project}/envelope/");
    url.set_path(&path);
    url.set_username("").ok()?;
    url.set_password(None).ok()?;
    url.query_pairs_mut()
        .clear()
        .append_pair("sentry_key", &key)
        .append_pair("sentry_version", "7");
    Some(url)
}

#[derive(Clone)]
pub struct Telemetry(Arc<Inner>);

struct Inner {
    directory: PathBuf,
    /// `None` when the device has no trusted certificates. The app then keeps
    /// the choices and sends nothing.
    http: Option<HttpClient>,
    destinations: Destinations,
    /// What the user turned off although the file could not be written. It
    /// applies to this process until the next successful write.
    withdrawn: Mutex<Withdrawn>,
    /// The reports of this process. Each defect is sent one time.
    reported: Mutex<HashSet<Report>>,
}

#[derive(Debug, Clone, Copy, Default)]
struct Withdrawn {
    analytics: bool,
    error_reports: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
enum Report {
    Frontend(FrontendError),
    /// The place in the code of the app where a panic started.
    Panic {
        file: String,
        line: u32,
        column: u32,
    },
}

fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}

impl Telemetry {
    pub fn new(directory: PathBuf, http: Option<HttpClient>, destinations: Destinations) -> Self {
        Self(Arc::new(Inner {
            directory,
            http,
            destinations,
            withdrawn: Mutex::default(),
            reported: Mutex::default(),
        }))
    }

    /// Reads the file each time, because another app process can change it. An
    /// unreadable file is no answer, so the app sends nothing and asks again.
    fn current(&self, withdrawn: Withdrawn) -> Option<Stored> {
        let bytes = fs::read(self.0.directory.join(CHOICES_FILE)).ok()?;
        let mut stored: Stored = serde_json::from_slice(&bytes).ok()?;
        stored.choices.analytics &= !withdrawn.analytics;
        stored.choices.error_reports &= !withdrawn.error_reports;
        // The ID ends with the permission, so a new permission gets a new one.
        if !stored.choices.analytics {
            stored.installation_id = None;
        }
        Some(stored)
    }

    fn effective(&self) -> Option<Stored> {
        let withdrawn = *lock(&self.0.withdrawn);
        self.current(withdrawn)
    }

    pub fn status(&self) -> TelemetryStatus {
        let stored = self.effective();
        TelemetryStatus {
            answered: stored.is_some(),
            choices: stored.map_or_else(Choices::default, |stored| stored.choices),
        }
    }

    /// Stores the choices for every app process. This waits for another process
    /// that changes them, so call it on a thread that may block.
    pub fn update(&self, changes: ChoiceChanges) -> Result<TelemetryStatus, CommandError> {
        let mut withdrawn = lock(&self.0.withdrawn);
        if let Err(error) = self.change(changes, *withdrawn) {
            tracing::warn!(kind = ?error.kind(), "telemetry_choices_not_stored");
            // Do not send something that the user turned off only because the
            // disk is full.
            withdrawn.analytics |= changes.analytics == Some(false);
            withdrawn.error_reports |= changes.error_reports == Some(false);
            return Err(ErrorCode::StorageFailed.into());
        }
        *withdrawn = Withdrawn::default();
        drop(withdrawn);
        Ok(self.status())
    }

    fn change(&self, changes: ChoiceChanges, withdrawn: Withdrawn) -> io::Result<()> {
        let _lock = lock_private_file(&self.0.directory, LOCK_FILE)?;
        let old = self.current(withdrawn);
        let choices = old
            .as_ref()
            .map_or_else(Choices::default, |old| old.choices);
        let choices = Choices {
            analytics: changes.analytics.unwrap_or(choices.analytics),
            error_reports: changes.error_reports.unwrap_or(choices.error_reports),
        };
        let old_id = old.and_then(|old| old.installation_id);
        self.store(&Stored {
            choices,
            installation_id: choices.analytics.then(|| old_id.unwrap_or_else(random_id)),
        })
    }

    fn store(&self, value: &Stored) -> io::Result<()> {
        let directory = &self.0.directory;
        create_private_directory(directory)?;
        let temporary = directory.join(format!(".{CHOICES_FILE}.{}.tmp", Uuid::now_v7()));
        let written =
            write_private_file(&temporary, &serde_json::to_vec(value)?).and_then(|file| {
                // Windows does not rename an open file.
                drop(file);
                fs::rename(&temporary, directory.join(CHOICES_FILE))
            });
        if written.is_err() {
            let _ = fs::remove_file(&temporary);
        }
        written
    }

    /// Sends an event when the user allows analytics. A failure loses it.
    pub async fn record(&self, event: UsageEvent) {
        let id = self.effective().and_then(|stored| stored.installation_id);
        let (Some(id), Some((endpoint, token))) = (id, &self.0.destinations.posthog) else {
            return;
        };
        let Ok(url) = endpoint.directory(&["i", "v0", "e"]) else {
            return;
        };
        let body = usage_body(event, id, token, &AppInfo::current(), now());
        self.send(url, endpoint.allow_http, Body::Json(body)).await;
    }

    /// Sends a defect of the frontend when the user allows error reports.
    pub async fn report(&self, error: FrontendError) -> Result<(), CommandError> {
        error.validate()?;
        self.report_once(Report::Frontend(error)).await;
        Ok(())
    }

    async fn report_once(&self, report: Report) {
        let allowed = self.status().choices.error_reports;
        let (true, Some(url)) = (allowed, &self.0.destinations.glitchtip) else {
            return;
        };
        {
            let mut reported = lock(&self.0.reported);
            if reported.len() >= MAX_REPORTS || !reported.insert(report.clone()) {
                return;
            }
        }
        let body = envelope(&report, random_id(), &AppInfo::current(), now());
        let body = Body::Bytes {
            content_type: "application/x-sentry-envelope".to_owned(),
            body,
        };
        // Only a test uses HTTP.
        let allow_http = cfg!(test);
        self.send(url.clone(), allow_http, body).await;
    }

    async fn send(&self, url: Url, allow_http: bool, body: Body) {
        let Some(http) = &self.0.http else {
            return;
        };
        let started = Instant::now();
        let result = http
            .send(Request {
                method: Method::POST,
                url,
                allow_http,
                credential: None,
                body: Some(body),
            })
            .await;
        log_result(Operation::TelemetrySend, None, None, started, &result);
    }

    /// Also reports a panic of the Rust code. The report contains only the
    /// place, because the message of a panic can contain data.
    pub fn install_panic_hook(&self) {
        let telemetry = self.clone();
        let next = std::panic::take_hook();
        std::panic::set_hook(Box::new(move |info| {
            if let Some(place) = info.location() {
                let report = Report::Panic {
                    file: source_file(place.file()),
                    line: place.line(),
                    column: place.column(),
                };
                let telemetry = telemetry.clone();
                tauri::async_runtime::spawn(async move { telemetry.report_once(report).await });
            }
            next(info);
        }));
    }
}

/// Removes the directories of the machine that built the app.
fn source_file(path: &str) -> String {
    let path = path.replace('\\', "/");
    let start = ["/src-tauri/", "/registry/src/", "/library/"]
        .iter()
        .find_map(|part| path.find(part).map(|index| index + 1));
    match start {
        Some(start) => path[start..].to_owned(),
        None if path.starts_with("src/") => path,
        None => path.rsplit('/').next().unwrap_or_default().to_owned(),
    }
}

/// An ID without a time, which a version 7 UUID would contain.
fn random_id() -> Uuid {
    let mut bytes = [0; 16];
    getrandom::fill(&mut bytes).expect("the operating system has random numbers");
    uuid::Builder::from_random_bytes(bytes).into_uuid()
}

fn now() -> String {
    OffsetDateTime::from(SystemTime::now())
        .format(&Rfc3339)
        .unwrap_or_default()
}

fn usage_body(
    event: UsageEvent,
    installation_id: Uuid,
    token: &str,
    app: &AppInfo,
    timestamp: String,
) -> Value {
    let mut properties = json!({
        // PostHog then creates no profile of a person and derives no place from
        // the IP address.
        "$process_person_profile": false,
        "$geoip_disable": true,
        "app_version": app.version,
        "os": app.os,
        "platform": app.platform,
    });
    if let Some(service_id) = event.service_id() {
        properties["service_id"] = service_id.as_str().into();
    }
    json!({
        "api_key": token,
        "event": event.name(),
        "distinct_id": installation_id,
        "properties": properties,
        "timestamp": timestamp,
    })
}

fn envelope(report: &Report, event_id: Uuid, app: &AppInfo, timestamp: String) -> Vec<u8> {
    let (platform, name, frames) = match report {
        Report::Frontend(error) => {
            let frames: Vec<_> = error
                .frames
                .iter()
                // Sentry expects the newest frame last.
                .rev()
                .map(|frame| {
                    json!({
                        "filename": frame.file,
                        "function": frame.function,
                        "lineno": frame.line,
                        "colno": frame.column,
                        "in_app": true,
                    })
                })
                .collect();
            ("javascript", error.name.as_str(), frames)
        }
        Report::Panic { file, line, column } => (
            "native",
            "panic",
            vec![json!({
                "filename": file,
                "lineno": line,
                "colno": column,
                "in_app": true,
            })],
        ),
    };
    let event_id = event_id.simple().to_string();
    let event = json!({
        "event_id": event_id,
        "timestamp": timestamp,
        "platform": platform,
        "level": "error",
        "release": format!("delidev@{}", app.version),
        "tags": { "os": app.os, "platform": app.platform },
        "exception": { "values": [{ "type": name, "stacktrace": { "frames": frames } }] },
    })
    .to_string();
    format!(
        "{}\n{}\n{event}\n",
        json!({ "event_id": event_id }),
        json!({ "type": "event", "length": event.len() }),
    )
    .into_bytes()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        http::{
            Limits,
            testing::{Fixture, ok},
        },
        operation::testing::capture_logs,
    };

    fn telemetry(directory: &std::path::Path, fixture: Option<&Fixture>) -> Telemetry {
        let destinations = fixture.map_or_else(Destinations::default, |fixture| Destinations {
            posthog: Some((
                Endpoint {
                    url: fixture.url.clone(),
                    allow_http: true,
                },
                "phc_public".to_owned(),
            )),
            glitchtip: Some(fixture.url.join("api/1/envelope/").unwrap()),
        });
        let http = HttpClient::new(Limits::default()).ok();
        Telemetry::new(directory.to_owned(), http, destinations)
    }

    fn run<T>(work: impl Future<Output = T>) -> T {
        tauri::async_runtime::block_on(work)
    }

    fn temporary() -> PathBuf {
        std::env::temp_dir().join(format!("delidev-telemetry-{}", Uuid::now_v7()))
    }

    fn frontend_error(name: &str) -> FrontendError {
        FrontendError {
            name: name.to_owned(),
            frames: vec![
                Frame {
                    file: "index.1a2b.js".to_owned(),
                    function: Some("submit".to_owned()),
                    line: 1,
                    column: 20,
                },
                Frame {
                    file: "react.js".to_owned(),
                    function: None,
                    line: 2,
                    column: 30,
                },
            ],
        }
    }

    const BOTH: ChoiceChanges = ChoiceChanges {
        analytics: Some(true),
        error_reports: Some(true),
    };
    const NONE: ChoiceChanges = ChoiceChanges {
        analytics: Some(false),
        error_reports: Some(false),
    };

    #[test]
    fn sends_nothing_before_an_answer_or_after_a_refusal() {
        let directory = temporary();
        let fixture = Fixture::new(vec![ok(json!({}))]);
        let telemetry = telemetry(&directory, Some(&fixture));
        assert_eq!(
            telemetry.status(),
            TelemetryStatus {
                answered: false,
                choices: Choices::default(),
            }
        );
        run(telemetry.record(UsageEvent::AppStarted));
        run(telemetry.report(frontend_error("TypeError"))).unwrap();

        let status = telemetry.update(NONE).unwrap();
        assert!(status.answered);
        run(telemetry.record(UsageEvent::AppStarted));
        run(telemetry.report(frontend_error("TypeError"))).unwrap();
        assert!(fixture.received().is_empty());
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn the_choices_are_independent_and_stay_after_a_restart() {
        let directory = temporary();
        let fixture = Fixture::new(vec![ok(json!({}))]);
        let choices = Choices {
            analytics: false,
            error_reports: true,
        };
        telemetry(&directory, Some(&fixture))
            .update(ChoiceChanges {
                analytics: None,
                error_reports: Some(true),
            })
            .unwrap();

        let telemetry = telemetry(&directory, Some(&fixture));
        assert_eq!(telemetry.status().choices, choices);
        run(telemetry.record(UsageEvent::AppStarted));
        run(telemetry.report(frontend_error("TypeError"))).unwrap();
        // The second report of the same defect.
        run(telemetry.report(frontend_error("TypeError"))).unwrap();
        assert_eq!(fixture.lines(), ["POST /api/1/envelope/"]);
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn an_installation_id_ends_with_the_permission() {
        let directory = temporary();
        let telemetry = telemetry(&directory, None);
        let id = |telemetry: &Telemetry| {
            telemetry
                .effective()
                .and_then(|stored| stored.installation_id)
        };
        telemetry.update(BOTH).unwrap();
        let first = id(&telemetry);
        assert!(first.is_some());
        telemetry.update(BOTH).unwrap();
        assert_eq!(id(&telemetry), first);
        telemetry.update(NONE).unwrap();
        assert_eq!(id(&telemetry), None);
        telemetry.update(BOTH).unwrap();
        assert_ne!(id(&telemetry), first);
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn a_choice_that_cannot_be_stored_still_stops_the_sending() {
        let directory = temporary();
        let telemetry = telemetry(&directory, None);
        telemetry.update(BOTH).unwrap();
        let first = telemetry.effective().unwrap().installation_id;

        // A directory in place of the lock file makes every write fail.
        let lock_file = directory.join(LOCK_FILE);
        fs::remove_file(&lock_file).unwrap();
        fs::create_dir(&lock_file).unwrap();
        let no_analytics = ChoiceChanges {
            analytics: Some(false),
            error_reports: None,
        };
        assert_eq!(
            telemetry.update(no_analytics),
            Err(ErrorCode::StorageFailed.into())
        );
        let choices = telemetry.status().choices;
        assert!(!choices.analytics && choices.error_reports);

        // Another change does not turn it on again, and a new permission starts
        // with a new ID.
        fs::remove_dir(&lock_file).unwrap();
        let no_reports = ChoiceChanges {
            analytics: None,
            error_reports: Some(false),
        };
        let choices = telemetry.update(no_reports).unwrap().choices;
        assert_eq!(choices, Choices::default());
        telemetry.update(BOTH).unwrap();
        assert_ne!(telemetry.effective().unwrap().installation_id, first);
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn a_choice_applies_to_every_app_process() {
        let directory = temporary();
        let fixture = Fixture::new(vec![ok(json!({}))]);
        let first = telemetry(&directory, Some(&fixture));
        let second = telemetry(&directory, Some(&fixture));
        first.update(BOTH).unwrap();
        assert_eq!(second.status(), first.status());
        second.update(NONE).unwrap();
        run(first.record(UsageEvent::AppStarted));
        run(first.report(frontend_error("TypeError"))).unwrap();
        assert!(fixture.received().is_empty());
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn an_event_has_exactly_the_documented_fields() {
        let app = AppInfo::current();
        let event = UsageEvent::ConnectionAdded {
            service_id: ServiceId::SearchConsole,
        };
        assert_eq!(
            usage_body(event, Uuid::nil(), "phc", &app, "T".to_owned()),
            json!({
                "api_key": "phc",
                "event": "connection_added",
                "distinct_id": Uuid::nil(),
                "timestamp": "T",
                "properties": {
                    "$process_person_profile": false,
                    "$geoip_disable": true,
                    "app_version": app.version,
                    "os": app.os,
                    "platform": app.platform,
                    "service_id": "search_console",
                },
            })
        );
    }

    #[test]
    fn a_report_has_the_newest_frame_last() {
        let report = Report::Frontend(frontend_error("TypeError"));
        let body = envelope(
            &report,
            Uuid::nil(),
            &AppInfo::current(),
            "2026-01-01T00:00:00Z".to_owned(),
        );
        let text = String::from_utf8(body).unwrap();
        let lines: Vec<&str> = text.lines().collect();
        assert_eq!(lines.len(), 3);
        let item: Value = serde_json::from_str(lines[1]).unwrap();
        assert_eq!(item["length"], lines[2].len());
        let event: Value = serde_json::from_str(lines[2]).unwrap();
        let exception = &event["exception"]["values"][0];
        assert_eq!(exception["type"], "TypeError");
        assert_eq!(
            exception["stacktrace"]["frames"][1]["filename"],
            "index.1a2b.js"
        );
        assert!(exception.get("value").is_none());
    }

    #[test]
    fn rejects_a_report_with_other_text() {
        let telemetry = telemetry(&temporary(), None);
        for name in [
            "",
            "Error: https://example.test/?token=x",
            "two words",
            "a@b.test",
        ] {
            assert_eq!(
                run(telemetry.report(frontend_error(name))),
                Err(CommandError::invalid(Field::Resource)),
                "{name}"
            );
        }
        let mut error = frontend_error("Error");
        error.frames[0].file = "https://example.test/a.js".to_owned();
        assert!(run(telemetry.report(error)).is_err());
    }

    #[test]
    fn a_process_sends_a_limited_number_of_reports() {
        let directory = temporary();
        let fixture = Fixture::new((0..MAX_REPORTS + 1).map(|_| ok(json!({}))).collect());
        let telemetry = telemetry(&directory, Some(&fixture));
        telemetry.update(BOTH).unwrap();
        for index in 0..MAX_REPORTS + 5 {
            run(telemetry.report(frontend_error(&format!("E{index}")))).unwrap();
        }
        assert_eq!(fixture.received().len(), MAX_REPORTS);
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn reads_a_dsn() {
        let url = envelope_url("https://key@errors.example.test/prefix/42").unwrap();
        assert_eq!(
            url.as_str(),
            "https://errors.example.test/prefix/api/42/envelope/?sentry_key=key&sentry_version=7"
        );
        for dsn in [
            "http://key@errors.example.test/42",
            "https://errors.example.test/42",
            "https://key@errors.example.test/",
            "no",
        ] {
            assert!(envelope_url(dsn).is_none(), "{dsn}");
        }
        assert!(
            Destinations::new(Some(""), None, Some(""))
                .posthog
                .is_none()
        );
        assert!(Destinations::new(Some("t"), None, None).posthog.is_some());
    }

    #[test]
    fn a_panic_report_names_no_directory_of_the_build() {
        for (path, expected) in [
            (
                "/home/runner/w/apps/delidev/src-tauri/src/core.rs",
                "src-tauri/src/core.rs",
            ),
            ("src/core.rs", "src/core.rs"),
            (
                r"C:\Users\me\.cargo\registry\src\index\url-2\src\lib.rs",
                "registry/src/index/url-2/src/lib.rs",
            ),
            ("/home/me/other.rs", "other.rs"),
        ] {
            assert_eq!(source_file(path), expected);
        }
    }

    #[test]
    fn the_log_contains_no_destination() {
        let directory = temporary();
        let fixture = Fixture::new(vec![ok(json!({}))]);
        let telemetry = telemetry(&directory, Some(&fixture));
        telemetry.update(BOTH).unwrap();
        let logs = capture_logs(|| run(telemetry.record(UsageEvent::SyncEnabled)));
        assert!(logs.contains("TelemetrySend"), "{logs}");
        assert!(!logs.contains("phc_public") && !logs.contains("127.0.0.1"));
        fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn reads_the_events_of_the_frontend() {
        let read = |value: Value| serde_json::from_value::<UsageEvent>(value).ok();
        assert_eq!(
            read(json!({ "name": "app-started" })),
            Some(UsageEvent::AppStarted)
        );
        assert_eq!(
            read(json!({ "name": "connection-opened", "serviceId": "sentry" })),
            Some(UsageEvent::ConnectionOpened {
                service_id: ServiceId::Sentry
            })
        );
        assert_eq!(read(json!({ "name": "free text" })), None);
    }
}
