// SPDX-License-Identifier: FSL-1.1-ALv2

//! The replay validator and dispatch adapters parse the same closed payload
//! types.
use std::collections::BTreeMap;

use serde::Deserialize;
use uuid::Uuid;

use crate::Kind;

pub const OUTPUT_LIMIT: usize = 512 << 10;

#[derive(Clone, Copy, Default, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum Os {
    #[default]
    Linux,
    Macos,
    Windows,
}

#[derive(Clone, Copy, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Arch {
    Amd64,
    Arm64,
}

#[derive(Clone, Copy, Default, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Priority {
    Low,
    #[default]
    Normal,
    High,
}

#[derive(Clone, Copy, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Network {
    Outbound,
    None,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Placement {
    pub device_id: Option<String>,
    pub host_os: Option<Os>,
    pub arch: Option<Arch>,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields, default)]
pub struct Spec {
    #[serde(alias = "os")]
    pub guest_os: Option<Os>,
    pub base_image: Option<Os>,
    pub snapshot_id: Option<String>,
    pub template_id: Option<String>,
    #[serde(alias = "vcpuCount")]
    pub vcpu: Option<i32>,
    pub memory_mib: Option<i64>,
    pub disk_gib: Option<i64>,
    pub priority: Priority,
    pub max_queue_wait_ms: Option<u64>,
    pub idle_ttl_ms: Option<u64>,
    pub max_ttl_ms: Option<u64>,
    pub placement: Placement,
    pub network_mode: Option<Network>,
    pub labels: BTreeMap<String, String>,
}

fn id(s: &str) -> bool {
    Uuid::parse_str(s)
        .is_ok_and(|v| v.get_version_num() == 7 && v.to_string() == s.to_ascii_lowercase())
}

impl Spec {
    fn valid(&self) -> bool {
        let p = &self.placement;
        let max = self.max_ttl_ms.unwrap_or(604_800_000);
        [
            self.base_image.is_some(),
            self.snapshot_id.is_some(),
            self.template_id.is_some(),
        ]
        .into_iter()
        .filter(|v| *v)
        .count()
            <= 1
            && self
                .guest_os
                .zip(self.base_image)
                .is_none_or(|(x, y)| x == y)
            && self.snapshot_id.as_deref().is_none_or(id)
            && self.template_id.as_deref().is_none_or(id)
            && p.device_id
                .as_deref()
                .is_none_or(|s| id(s) && p.arch.is_none() && p.host_os.is_none())
            && self.vcpu.is_none_or(|n| n > 0)
            && self.memory_mib.is_none_or(|n| n > 0)
            && self.disk_gib.is_none_or(|n| n > 0)
            && (1..=604_800_000).contains(&max)
            && self.idle_ttl_ms.is_none_or(|ms| (1..=max).contains(&ms))
            && self
                .max_queue_wait_ms
                .is_none_or(|ms| (1..=86_400_000).contains(&ms))
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Exec {
    pub sandbox_id: String,
    pub argv: Vec<String>,
    #[serde(default)]
    pub cwd: String,
    #[serde(default)]
    pub env: BTreeMap<String, String>,
    pub timeout_seconds: Option<u32>,
    pub max_output_bytes: Option<usize>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Handle {
    pub sandbox_id: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Read {
    pub sandbox_id: String,
    pub path: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Write {
    pub sandbox_id: String,
    pub path: String,
    pub content: String,
    pub mode: Option<u32>,
}

#[derive(Deserialize, Clone, Copy)]
#[serde(rename_all = "snake_case")]
pub enum Vendor {
    ClaudeCode,
    OpenaiCodex,
}

#[derive(Deserialize, Clone, Copy)]
#[serde(rename_all = "snake_case")]
pub enum Permission {
    ReadOnly,
    Ask,
    AutoApprove,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields, default)]
pub struct Agent {
    pub crew: bool,
    pub vendor: Option<Vendor>,
    pub prompt: String,
    pub sandbox_spec: Option<Spec>,
    pub existing_sandbox_id: Option<String>,
    pub workspace_path: String,
    pub permission_mode: Option<Permission>,
    pub session_secret_ids: Vec<String>,
    pub output_schema_json: String,
    pub fallback_vendors: Vec<Vendor>,
    pub label: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Send {
    pub session_id: String,
    pub text: String,
}

fn text(s: &str) -> bool {
    !s.trim().is_empty() && !s.contains('\0')
}

pub(crate) fn valid(kind: Kind, raw: &str) -> bool {
    use serde_json::from_str;
    if !raw.starts_with('{') {
        return false;
    }
    match kind {
        Kind::DevicesList => from_str::<BTreeMap<String, ()>>(raw).is_ok_and(|map| map.is_empty()),
        Kind::SandboxProvision => from_str::<Spec>(raw).is_ok_and(|s| s.valid()),
        Kind::SandboxExec => from_str::<Exec>(raw).is_ok_and(|e| {
            id(&e.sandbox_id)
                && e.argv.first().is_some_and(|s| text(s))
                && e.argv.iter().all(|s| !s.contains('\0'))
                && e.max_output_bytes.is_none_or(|n| n <= OUTPUT_LIMIT)
                && e.timeout_seconds != Some(0)
        }),
        Kind::SandboxReadFile => {
            from_str::<Read>(raw).is_ok_and(|r| id(&r.sandbox_id) && text(&r.path))
        }
        Kind::SandboxWriteFile => from_str::<Write>(raw)
            .is_ok_and(|r| id(&r.sandbox_id) && text(&r.path) && r.mode.is_none_or(|m| m <= 0o777)),
        Kind::SandboxSnapshot | Kind::SandboxPause | Kind::SandboxResume | Kind::SandboxRelease => {
            from_str::<Handle>(raw).is_ok_and(|s| id(&s.sandbox_id))
        }
        Kind::CrewSend => from_str::<Send>(raw).is_ok_and(|s| id(&s.session_id) && text(&s.text)),
        Kind::Agent => from_str::<Agent>(raw).is_ok_and(|a| {
            a.crew
                && text(&a.prompt)
                && a.existing_sandbox_id
                    .as_deref()
                    .is_none_or(|s| id(s) && a.sandbox_spec.is_none())
                && a.sandbox_spec.is_none_or(|s| {
                    s.valid() && s.network_mode.is_none() && s.placement.host_os.is_none()
                })
                && a.session_secret_ids.iter().all(|s| id(s))
        }),
        _ => false,
    }
}
