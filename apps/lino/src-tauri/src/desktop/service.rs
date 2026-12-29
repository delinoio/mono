// SPDX-License-Identifier: Apache-2.0
//! One local command per authenticated socket connection.
use std::{
    fs::{self, File, TryLockError},
    io,
    time::{Duration, Instant},
};

use serde::{Deserialize, Serialize};
use tokio::{
    io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader},
    sync::Mutex,
    time::timeout,
};
use uuid::Uuid;
use zeroize::Zeroizing;

#[cfg(any(target_os = "macos", windows))]
use super::{installer, platform};
#[cfg(all(test, target_os = "linux"))]
#[path = "tests/service.rs"]
mod fixture;
#[cfg(all(test, target_os = "linux"))]
use fixture::{installer, platform};

type Result<T> = std::result::Result<T, &'static str>;
const UNAVAILABLE: &str = "unavailable";
const CONFLICT: &str = "organization_conflict";
const INVALID: &str = "invalid_request";
const CHANGED: &str = "impact_changed";

#[derive(Serialize, Deserialize, Debug, Clone, Copy, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum Action {
    Status,
    Install,
    Repair,
    Enroll,
    Pause,
    Resume,
    Impact,
    Image,
    Uninstall,
}

#[derive(Default, Clone, Deserialize, Serialize)]
#[serde(default, rename_all(serialize = "camelCase"))]
pub struct Status {
    #[serde(skip_serializing)]
    error: String,
    #[serde(skip_deserializing)]
    installed: bool,
    #[serde(skip_deserializing)]
    needs_repair: bool,
    version: String,
    organization_id: String,
    pending_organization_id: String,
    device_id: String,
    enrollment_pending: bool,
    connected: bool,
    new_work_paused: bool,
    sandboxes: u64,
    snapshots: u64,
    images: u64,
    linux_ready: bool,
    cpu_count: u32,
    memory_mib: i64,
    free_disk_bytes: i64,
    supported: bool,
    #[serde(default, deserialize_with = "nullable_list")]
    sandbox_ids: Vec<String>,
    #[serde(skip_deserializing)]
    confirmation: String,
}

fn nullable_list<'de, D: serde::Deserializer<'de>>(
    deserializer: D,
) -> std::result::Result<Vec<String>, D::Error> {
    Ok(Option::deserialize(deserializer)?.unwrap_or_default())
}

impl Status {
    fn check(&self, org: &str) -> Result<()> {
        if org.is_empty() {
            return Err(INVALID);
        }
        if [&self.organization_id, &self.pending_organization_id]
            .iter()
            .any(|id| !id.is_empty() && id.as_str() != org)
        {
            return Err(CONFLICT);
        }
        Ok(())
    }

    fn decode(data: &[u8]) -> Result<Self> {
        let mut s: Self = serde_json::from_slice(data).map_err(|_| UNAVAILABLE)?;
        match s.error.as_str() {
            "" if !s.version.is_empty() => {}
            "organization_conflict" => return Err(CONFLICT),
            "enrollment_token_invalid" => return Err("enrollment_token_invalid"),
            "enrollment_failed" => return Err("enrollment_failed"),
            "billing_required" => return Err("billing_required"),
            "invalid_request" => return Err(INVALID),
            "not_enrolled" => return Err("not_enrolled"),
            "image_failed" => return Err("image_failed"),
            "permission_denied" => return Err("permission_denied"),
            _ => return Err(UNAVAILABLE),
        }
        s.installed = true;
        s.needs_repair = !installer::compatible(&s.version);
        s.sandbox_ids.sort_unstable();
        Ok(s)
    }
}

#[derive(Deserialize, Serialize)]
struct Pending {
    organization_id: String,
    token: Zeroizing<String>,
}

fn pending() -> Result<Option<Pending>> {
    match platform::pending()? {
        Some(data) => serde_json::from_slice(&Zeroizing::new(data)).map_err(|_| UNAVAILABLE),
        None => Ok(None),
    }
}

#[cfg(any(target_os = "macos", windows))]
fn enrollment_lock_dir() -> Option<std::path::PathBuf> {
    dirs::data_local_dir().map(|dir| dir.join("io.delino.lino"))
}

#[cfg(all(test, target_os = "linux"))]
use fixture::enrollment_lock_dir;

fn try_enrollment_lock() -> io::Result<Option<File>> {
    let dir = enrollment_lock_dir().ok_or(io::ErrorKind::NotFound)?;
    fs::create_dir_all(&dir)?;
    let file = File::options()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .open(dir.join("ownsand-enrollment.lock"))?;
    match file.try_lock() {
        Ok(()) => Ok(Some(file)),
        Err(TryLockError::WouldBlock) => Ok(None),
        Err(TryLockError::Error(error)) => Err(error),
    }
}

fn enrollment_lock() -> Result<File> {
    try_enrollment_lock()
        .map_err(|_| UNAVAILABLE)?
        .ok_or(UNAVAILABLE)
}

#[derive(Serialize)]
struct Request<'a> {
    action: Action,
    #[serde(skip_serializing_if = "str::is_empty")]
    organization_id: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    token: &'a str,
}

async fn request(action: Action, organization_id: &str, token: &str) -> Result<Status> {
    let deadline = match action {
        Action::Image => 1860,
        Action::Enroll => 120,
        _ => 10,
    };
    let mut request = Zeroizing::new(
        serde_json::to_vec(&Request {
            action,
            organization_id,
            token,
        })
        .map_err(|_| INVALID)?,
    );
    request.push(b'\n');
    if request.len() > 8192 {
        return Err(INVALID);
    }
    timeout(Duration::from_secs(deadline), async {
        let mut stream = platform::connect().await.map_err(|e| match e.kind() {
            io::ErrorKind::NotFound | io::ErrorKind::ConnectionRefused => "missing",
            io::ErrorKind::PermissionDenied => "permission_denied",
            _ => UNAVAILABLE,
        })?;
        stream.write_all(&request).await.map_err(|_| UNAVAILABLE)?;
        let mut data = Vec::new();
        BufReader::new(stream.take(1024 * 1024))
            .read_until(b'\n', &mut data)
            .await
            .map_err(|_| UNAVAILABLE)?;
        if data.last() != Some(&b'\n') {
            return Err(UNAVAILABLE);
        }
        Status::decode(&data)
    })
    .await
    .map_err(|_| UNAVAILABLE)?
}

async fn read_status() -> Result<Status> {
    match request(Action::Status, "", "").await {
        Err("missing") => {
            let installed = platform::installed();
            Ok(Status {
                installed,
                needs_repair: installed,
                supported: platform::platform().is_some(),
                ..Default::default()
            })
        }
        other => other,
    }
}

pub async fn status() -> Result<Status> {
    let status = read_status().await?;
    if !status.device_id.is_empty() && clean_up_enrolled_status().await.is_err() {
        tracing::warn!("enrollment_cleanup_failed");
    }
    Ok(status)
}

async fn clean_up_enrolled_status() -> Result<()> {
    let Some(_lock) = try_enrollment_lock().map_err(|_| UNAVAILABLE)? else {
        return Ok(());
    };
    if platform::pending()?.map(Zeroizing::new).is_none() {
        return Ok(());
    }
    // An older reply can arrive after repair and a new enrollment attempt.
    // Confirm the current device while holding the lock used by credential
    // writers.
    if !read_status().await?.device_id.is_empty() {
        platform::forget()?;
    }
    Ok(())
}

fn forget_enrollment() {
    if platform::forget().is_err() {
        tracing::warn!("enrollment_cleanup_failed");
    }
}

#[derive(Debug, PartialEq, Eq, Clone, Copy)]
pub enum TrayState {
    Setup,
    Offline,
    Paused,
    Working(u64),
    Ready,
}
pub fn tray_state(result: Result<Status>) -> TrayState {
    match result {
        Ok(s)
            if !s.installed
                || s.needs_repair
                || !s.supported
                || s.device_id.is_empty()
                || !s.linux_ready =>
        {
            TrayState::Setup
        }
        Ok(s) if !s.connected => TrayState::Offline,
        Ok(s) if s.new_work_paused => TrayState::Paused,
        Ok(s) if s.sandboxes > 0 => TrayState::Working(s.sandboxes),
        Ok(_) => TrayState::Ready,
        Err(_) => TrayState::Offline,
    }
}

struct Review {
    id: String,
    at: Instant,
    status: Status,
}
impl Review {
    fn verify(&self, id: &str, current: &Status) -> Result<()> {
        let previous = &self.status;
        if self.id != id
            || self.at.elapsed() > Duration::from_secs(300)
            || previous.organization_id != current.organization_id
            || previous.device_id != current.device_id
            || previous.sandboxes != current.sandboxes
            || previous.sandbox_ids != current.sandbox_ids
            || previous.snapshots != current.snapshots
            || previous.images != current.images
        {
            return Err(CHANGED);
        }
        Ok(())
    }
}

#[derive(Default)]
pub struct Management {
    review: Mutex<Option<Review>>,
    mutation: Mutex<()>,
}

async fn enroll(org: &str, offered: Option<String>) -> Result<Status> {
    let _lock = enrollment_lock()?;
    let current = read_status().await?;
    if !current.device_id.is_empty() {
        forget_enrollment();
    }
    current.check(org)?;
    if !current.device_id.is_empty() {
        return Ok(current);
    }
    if !current.installed || current.needs_repair || !current.supported {
        return Err(UNAVAILABLE);
    }

    let enrollment = if let Some(existing) = pending()? {
        if existing.organization_id != org {
            return Err(CONFLICT);
        }
        existing
    } else {
        let token = offered.filter(|v| !v.is_empty()).ok_or("missing_token")?;
        let new = Pending {
            organization_id: org.into(),
            token: Zeroizing::new(token),
        };
        platform::save(&Zeroizing::new(
            serde_json::to_vec(&new).map_err(|_| INVALID)?,
        ))?;
        new
    };
    let result = request(Action::Enroll, org, &enrollment.token).await;
    if matches!(result, Err("enrollment_token_invalid")) {
        forget_enrollment();
        return Err("enrollment_token_invalid");
    }
    if let Ok(s) = &result {
        if s.organization_id != org || s.device_id.is_empty() {
            return Err("enrollment_failed");
        }
        forget_enrollment();
    }
    result
}

pub(super) async fn remove_agent() -> Result<()> {
    let _lock = enrollment_lock()?;
    installer::run(true).await?;
    if platform::installed() {
        return Err("install_canceled");
    }
    if platform::forget().is_err() {
        tracing::warn!("enrollment_cleanup_failed");
        // Clear the secret and its organization even if the store can only
        // overwrite the entry.
        if platform::save(b"null").is_err() {
            tracing::warn!("enrollment_clear_failed");
        }
    }
    Ok(())
}

pub(super) async fn manage(
    state: &Management,
    action: Action,
    org: &str,
    token: Option<String>,
    confirmation: Option<String>,
) -> Result<Status> {
    if action == Action::Status {
        let mut s = status().await?;
        if s.device_id.is_empty() && s.installed && !s.needs_repair {
            match pending() {
                Ok(Some(entry)) => {
                    s.check(&entry.organization_id)?;
                    s.pending_organization_id = entry.organization_id;
                }
                Ok(None) => {}
                Err(_) => tracing::warn!("enrollment_read_failed"),
            }
        }
        return Ok(s);
    }
    let _guard = state.mutation.try_lock().map_err(|_| UNAVAILABLE)?;
    if action == Action::Enroll {
        return enroll(org, token).await;
    }
    let current = read_status().await?;
    current.check(org)?;
    match action {
        Action::Status | Action::Enroll => unreachable!(),
        Action::Install | Action::Repair => {
            if current.installed && !current.needs_repair {
                return Ok(current);
            }
            if !current.supported {
                return Err("unsupported");
            }
            if current.installed && action == Action::Install {
                return Err("install_failed");
            }
            installer::run(false).await?;
            for _ in 0..30 {
                if let Ok(next) = read_status().await
                    && next.installed
                    && !next.needs_repair
                {
                    next.check(org)?;
                    return Ok(next);
                }
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
            Err("install_canceled")
        }
        Action::Pause | Action::Resume | Action::Image => request(action, org, "").await,
        Action::Impact | Action::Uninstall => {
            let mut impact = request(Action::Impact, "", "").await?;
            impact.check(org)?;
            if action == Action::Impact {
                let id = Uuid::now_v7().to_string();
                impact.confirmation = id.clone();
                *state.review.lock().await = Some(Review {
                    id,
                    at: Instant::now(),
                    status: impact.clone(),
                });
                return Ok(impact);
            }
            let review = state.review.lock().await.take().ok_or(CHANGED)?;
            review.verify(confirmation.as_deref().ok_or(CHANGED)?, &impact)?;
            remove_agent().await?;
            read_status().await
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn local_protocol_maps_to_desktop_and_fences_org() {
        let data=br#"{"version":"0.3.4","organization_id":"one","device_id":"d","linux_ready":true,"sandbox_ids":null,"connected":true,"supported":true}"#;
        let s = Status::decode(data).unwrap();
        assert!(s.check("one").is_ok());
        assert_eq!(s.check("two"), Err(CONFLICT));
        assert_eq!(serde_json::to_value(&s).unwrap()["organizationId"], "one");
        assert_eq!(tray_state(Ok(s)), TrayState::Ready);
        assert!(matches!(
            Status::decode(br#"{"error":"organization_conflict"}"#),
            Err(CONFLICT)
        ));
    }
    #[test]
    fn confirmation_cannot_authorize_changed_work() {
        let current = Status {
            sandbox_ids: vec!["new".into()],
            ..Default::default()
        };
        let review = Review {
            id: "abc".into(),
            at: Instant::now(),
            status: Status {
                sandbox_ids: vec!["previous".into()],
                ..Default::default()
            },
        };
        assert_eq!(review.verify("abc", &current), Err(CHANGED));
        assert_eq!(review.verify("wrong", &review.status), Err(CHANGED));
        assert!(review.verify("abc", &review.status).is_ok());
    }
}
