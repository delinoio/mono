// SPDX-License-Identifier: FSL-1.1-ALv2

//! Direct OwnSand operations. The service origin, organization and acting user
//! always come from the worker configuration and the claimed run.
mod relay;

use prost_types::Duration;
use sandflow_worker::{Execution, Kind, Response, Step, encode, payload};
use serde_json::json;
use tokio::time::Instant;

use crate::{
    own::*,
    rpc::{AttemptResult, Call, Error, Service},
};

const INVALID: &str = "Invalid OwnSand resource or continuation.";

struct Client<'a> {
    api: &'a Service,
    owner: &'a str,
    org: String,
    deadline: Instant,
}

fn duration(ms: u64) -> Duration {
    Duration {
        seconds: (ms / 1000) as i64,
        nanos: ((ms % 1000) * 1_000_000) as i32,
    }
}

pub fn spec_request(org: String, key: String, s: payload::Spec) -> CreateSandboxRequest {
    use payload::{Arch as Cpu, Network as Net, Os, Priority};
    use sandbox_source::Source;
    let guest = s.guest_os.or(s.base_image).unwrap_or_default();
    let source = if let Some(id) = s.snapshot_id {
        Source::SnapshotId(id)
    } else if let Some(id) = s.template_id {
        Source::TemplateId(id)
    } else {
        Source::BaseImage(match guest {
            Os::Linux => BaseImage::Linux,
            Os::Macos => BaseImage::Macos,
            Os::Windows => BaseImage::Windows,
        } as i32)
    };
    let p = s.placement;
    let placement =
        (p.device_id.is_some() || p.host_os.is_some() || p.arch.is_some()).then(|| Placement {
            device_id: p.device_id,
            host_os: p.host_os.map(|os| match os {
                Os::Linux => HostOs::Linux,
                Os::Macos => HostOs::Macos,
                Os::Windows => HostOs::Windows,
            } as i32),
            arch: p.arch.map(|arch| match arch {
                Cpu::Amd64 => Arch::Amd64,
                Cpu::Arm64 => Arch::Arm64,
            } as i32),
        });
    let network = match s.network_mode {
        Some(Net::None) => NetworkMode::None,
        None if guest == Os::Windows => NetworkMode::None,
        _ => NetworkMode::Outbound,
    };
    CreateSandboxRequest {
        organization_id: org,
        idempotency_key: key,
        source: Some(SandboxSource {
            source: Some(source),
        }),
        resources: Some(Resources {
            vcpu_count: s.vcpu.unwrap_or(2),
            memory_mib: s.memory_mib.unwrap_or(4096),
            disk_gib: s.disk_gib.unwrap_or(32),
        }),
        idle_ttl: Some(duration(
            s.idle_ttl_ms
                .unwrap_or(3_600_000.min(s.max_ttl_ms.unwrap_or(u64::MAX))),
        )),
        max_ttl: s.max_ttl_ms.map(duration),
        placement,
        network: Some(Network {
            mode: network as i32,
        }),
        labels: s.labels.into_iter().collect(),
        priority: match s.priority {
            Priority::Low => SandboxPriority::Low,
            Priority::Normal => SandboxPriority::Normal,
            Priority::High => SandboxPriority::High,
        } as i32,
        max_queue_wait: Some(duration(s.max_queue_wait_ms.unwrap_or(900_000))),
        lifetime_membership_id: String::new(),
    }
}

fn output(value: impl serde::Serialize) -> Response {
    Response {
        output: Some(encode(value)),
        ..Default::default()
    }
}

fn payload<T: serde::de::DeserializeOwned>(step: &Step) -> Call<T> {
    serde_json::from_str(step.payload.as_ref().ok_or(INVALID)?.get()).map_err(|_| INVALID)
}

impl Client<'_> {
    async fn devices(&self) -> AttemptResult<Response> {
        let mut devices = vec![];
        let mut token = String::new();
        loop {
            let page = self
                .api
                .poll::<ListDevicesResponse>(
                    self.deadline,
                    self.owner,
                    "delino.ownsand.v1.DeviceService/ListDevices",
                    ListDevicesRequest {
                        organization_id: self.org.clone(),
                        page_size: 100,
                        page_token: token.clone(),
                        state: None,
                    },
                )
                .await?;
            for d in page.devices {
                if d.organization_id != self.org || d.device_id.is_empty() {
                    return Err(INVALID.into());
                }
                let limits = d.limits.as_ref().map(|l| {
                    json!({
                        "vcpuCount": l.vcpu_count, "memoryMib": l.memory_mib,
                        "diskGib": l.disk_gib, "vcpuOvercommitPercent": l.vcpu_overcommit_percent
                    })
                });
                let allocation = d.allocation.as_ref().map(|a| {
                    json!({
                        "vcpuTotalCount": a.vcpu_total_count, "memoryMib": a.memory_mib,
                        "diskGib": a.disk_gib, "macosGuestCount": a.macos_guest_count
                    })
                });
                let load = d.host_load.as_ref().map(|l| {
                    json!({
                        "cpuBusyPerMille": l.cpu_busy_per_mille,
                        "availableMemoryMib": l.available_memory_mib,
                        "sampleTime": l.sample_time.map(|t|t.to_string())
                    })
                });
                devices.push(json!({
                    "deviceId": d.device_id, "name": d.name,
                    "state": d.state().as_str_name().trim_start_matches("DEVICE_STATE_").to_lowercase(),
                    "arch": d.arch().as_str_name().trim_start_matches("ARCH_").to_lowercase(),
                    "hostOs": d.host_os().as_str_name().trim_start_matches("HOST_OS_").to_lowercase(),
                    "limits": limits, "allocation": allocation, "hostLoad": load, "newWorkPaused": d.new_work_paused
                }));
            }
            if page.next_page_token.is_empty() {
                break;
            }
            if token == page.next_page_token || devices.len() > 10_000 {
                return Err(INVALID.into());
            }
            token = page.next_page_token;
        }
        Ok(output(devices))
    }

    async fn get(&self, id: &str) -> AttemptResult<Sandbox> {
        let s = self
            .api
            .poll::<GetSandboxResponse>(
                self.deadline,
                self.owner,
                "delino.ownsand.v1.SandboxService/GetSandbox",
                GetSandboxRequest {
                    organization_id: self.org.clone(),
                    sandbox_id: id.into(),
                },
            )
            .await?
            .sandbox
            .ok_or(INVALID)?;
        if s.organization_id != self.org || s.sandbox_id != id {
            return Err(INVALID.into());
        }
        Ok(s)
    }

    async fn provision(&self, step: &Step) -> AttemptResult<Response> {
        let a = step.latest();
        let disposable = step.kind != Kind::SandboxProvision;
        let spec = if disposable {
            payload::Spec {
                vcpu: Some(1),
                memory_mib: Some(1024),
                disk_gib: Some(16),
                idle_ttl_ms: Some(600_000),
                network_mode: (step.kind == Kind::Script).then_some(payload::Network::None),
                ..Default::default()
            }
        } else {
            payload(step)?
        };
        let expected = spec.guest_os.or(spec.base_image);
        let sandbox = if a.session_id.is_empty() {
            self.api
                .poll::<CreateSandboxResponse>(
                    self.deadline,
                    self.owner,
                    "delino.ownsand.v1.SandboxService/CreateSandbox",
                    spec_request(self.org.clone(), a.id.clone(), spec),
                )
                .await?
                .sandbox
                .ok_or(INVALID)?
        } else {
            self.get(&a.session_id).await?
        };
        if sandbox.organization_id != self.org || sandbox.sandbox_id.is_empty() {
            return Err(INVALID.into());
        }
        let mut result = Response {
            session_id: sandbox.sandbox_id.clone(),
            device_id: sandbox.device_id.clone(),
            ..Default::default()
        };
        match sandbox.state() {
            SandboxState::Queued | SandboxState::Creating | SandboxState::Unreachable => {
                result.pending = true
            }
            SandboxState::Running => {
                let os = sandbox.guest_os();
                if sandbox.device_id.is_empty()
                    || os == GuestOs::Unspecified
                    || (disposable && os != GuestOs::Linux)
                    || expected.is_some_and(|g| guest_os(g) != os)
                {
                    return Err(INVALID.into());
                }
                if disposable {
                    result.state = Some(encode(relay::State::new()?));
                    result.pending = true;
                } else {
                    result.output = Some(encode(json!({
                        "sandboxId": sandbox.sandbox_id, "deviceId": sandbox.device_id,
                        "guestOs": os.as_str_name().trim_start_matches("GUEST_OS_").to_lowercase(),
                        "restorePath": sandbox.restore_path().as_str_name().trim_start_matches("SANDBOX_RESTORE_PATH_").to_lowercase()
                    })));
                }
            }
            _ => return Err("OwnSand provisioning failed.".into()),
        }
        Ok(result)
    }

    async fn snapshot(&self, step: &Step, sandbox_id: String) -> AttemptResult<Response> {
        let saved = &step.latest().state;
        let snapshot = if let Some(raw) = saved {
            let id: String = serde_json::from_str(raw.get()).map_err(|_| INVALID)?;
            let snap = self
                .api
                .poll::<GetSnapshotResponse>(
                    self.deadline,
                    self.owner,
                    "delino.ownsand.v1.SnapshotService/GetSnapshot",
                    GetSnapshotRequest {
                        organization_id: self.org.clone(),
                        snapshot_id: id.clone(),
                    },
                )
                .await?
                .snapshot
                .ok_or(INVALID)?;
            if snap.snapshot_id != id {
                return Err(INVALID.into());
            }
            snap
        } else {
            // CreateSnapshot has no delivery key. Do not automatically resubmit
            // an ambiguous response as a pending poll.
            self.api
                .before::<CreateSnapshotResponse>(
                    self.deadline,
                    self.owner,
                    "delino.ownsand.v1.SnapshotService/CreateSnapshot",
                    CreateSnapshotRequest {
                        organization_id: self.org.clone(),
                        sandbox_id: sandbox_id.clone(),
                    },
                )
                .await
                .map_err(Error::message)?
                .snapshot
                .ok_or(INVALID)?
        };
        if snapshot.organization_id != self.org
            || snapshot.source_sandbox_id != sandbox_id
            || snapshot.snapshot_id.is_empty()
        {
            return Err(INVALID.into());
        }
        match snapshot.state() {
            SnapshotState::Ready => Ok(output(
                json!({"snapshotId":snapshot.snapshot_id,"state":"ready"}),
            )),
            SnapshotState::Creating => Ok(Response {
                pending: true,
                state: Some(encode(snapshot.snapshot_id)),
                device_id: snapshot.device_id,
                ..Default::default()
            }),
            _ => Err("OwnSand snapshot failed.".into()),
        }
    }

    async fn lifecycle(&self, step: &Step) -> AttemptResult<Response> {
        let id = payload::<payload::Handle>(step)?.sandbox_id.to_lowercase();
        if step.kind == Kind::SandboxSnapshot {
            return self.snapshot(step, id).await;
        }
        let org = self.org.clone();
        let mut s = self.get(&id).await?;
        let target = match step.kind {
            Kind::SandboxPause => SandboxState::Paused,
            Kind::SandboxResume => SandboxState::Running,
            Kind::SandboxRelease => SandboxState::Deleted,
            _ => return Err(INVALID.into()),
        };
        // OwnSand shares an outstanding delete, but needs a new request after
        // an agent error.
        let dispatch = step.kind == Kind::SandboxRelease
            || (step.latest().state.is_none() && s.state() != SandboxState::Deleting);
        if s.state() != target && dispatch {
            s = match step.kind {
                Kind::SandboxPause => {
                    self.api
                        .poll::<PauseSandboxResponse>(
                            self.deadline,
                            self.owner,
                            "delino.ownsand.v1.SandboxService/PauseSandbox",
                            PauseSandboxRequest {
                                organization_id: org,
                                sandbox_id: id.clone(),
                            },
                        )
                        .await?
                        .sandbox
                }
                Kind::SandboxResume => {
                    self.api
                        .poll::<ResumeSandboxResponse>(
                            self.deadline,
                            self.owner,
                            "delino.ownsand.v1.SandboxService/ResumeSandbox",
                            ResumeSandboxRequest {
                                organization_id: org,
                                sandbox_id: id.clone(),
                            },
                        )
                        .await?
                        .sandbox
                }
                Kind::SandboxRelease => {
                    self.api
                        .poll::<DeleteSandboxResponse>(
                            self.deadline,
                            self.owner,
                            "delino.ownsand.v1.SandboxService/DeleteSandbox",
                            DeleteSandboxRequest {
                                organization_id: org,
                                sandbox_id: id.clone(),
                            },
                        )
                        .await?
                        .sandbox
                }
                _ => return Err(INVALID.into()),
            }
            .ok_or(INVALID)?;
        }
        if s.sandbox_id != id || s.organization_id != self.org {
            return Err(INVALID.into());
        }
        if s.state() == target {
            return Ok(output(()));
        }
        if matches!(
            s.state(),
            SandboxState::Failed | SandboxState::Deleted | SandboxState::Unspecified
        ) || s.state() == SandboxState::Deleting && step.kind != Kind::SandboxRelease
        {
            return Err("OwnSand sandbox ended.".into());
        }
        Ok(Response {
            pending: true,
            state: Some(encode(true)),
            ..Default::default()
        })
    }
}

pub fn guest_os(os: payload::Os) -> GuestOs {
    match os {
        payload::Os::Linux => GuestOs::Linux,
        payload::Os::Macos => GuestOs::Macos,
        payload::Os::Windows => GuestOs::Windows,
    }
}

pub async fn execute(
    api: &Service,
    owner: &str,
    e: &Execution,
    step: &Step,
    deadline: Instant,
) -> AttemptResult<Response> {
    let c = Client {
        api,
        owner,
        org: e.organization_id.to_lowercase(),
        deadline,
    };
    match step.kind {
        Kind::DevicesList => c.devices().await,
        Kind::SandboxProvision => c.provision(step).await,
        Kind::SandboxPause | Kind::SandboxResume | Kind::SandboxRelease | Kind::SandboxSnapshot => {
            c.lifecycle(step).await
        }
        Kind::Script | Kind::Command if step.latest().state.is_none() => c.provision(step).await,
        Kind::Script
        | Kind::Command
        | Kind::SandboxExec
        | Kind::SandboxReadFile
        | Kind::SandboxWriteFile => c.relay(e, step).await,
        _ => Err(INVALID.into()),
    }
}
