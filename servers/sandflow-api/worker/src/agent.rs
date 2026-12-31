// SPDX-License-Identifier: FSL-1.1-ALv2

use sandflow_worker::{Execution, Kind, Response, Step, encode, payload};
use serde::{Deserialize, Serialize};
use serde_json::json;
use tokio::time::Instant;

use crate::{
    crew::*,
    flow,
    rpc::{AttemptResult, Service},
};

#[derive(Default, Serialize, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Turn {
    cursor: u64,
    started: bool,
    text: String,
    #[serde(default)]
    followup: Phase,
}

#[derive(Default, Serialize, Deserialize, PartialEq, Eq)]
enum Phase {
    #[default]
    Scan,
    Submit,
    Observe,
}

fn vendor_code(v: payload::Vendor) -> i32 {
    match v {
        payload::Vendor::ClaudeCode => AgentVendor::ClaudeCode as i32,
        payload::Vendor::OpenaiCodex => AgentVendor::OpenaiCodex as i32,
    }
}

fn direct_spec(spec: payload::Spec, workspace_path: String) -> SandboxSpec {
    use crate::own::sandbox_source::Source;
    let guest = crate::ownsand::guest_os(spec.guest_os.or(spec.base_image).unwrap_or_default());
    let req = crate::ownsand::spec_request(String::new(), String::new(), spec);
    let resources = req.resources.unwrap_or_default();
    let placement = req.placement.unwrap_or_default();
    let source = req.source.and_then(|s| s.source).map(|s| match s {
        Source::BaseImage(_) => sandbox_spec::Source::BaseImage(guest as i32),
        Source::SnapshotId(id) => sandbox_spec::Source::OwnsandSnapshotId(id),
        Source::TemplateId(id) => sandbox_spec::Source::OwnsandTemplateId(id),
    });
    SandboxSpec {
        guest_os: guest as i32,
        source,
        vcpu_count: resources.vcpu_count,
        memory_mib: resources.memory_mib,
        disk_gib: resources.disk_gib,
        workspace_path,
        device_id: placement.device_id,
        arch: placement.arch,
        idle_ttl: req.idle_ttl,
        max_ttl: req.max_ttl,
        priority: req.priority,
        max_queue_wait: req.max_queue_wait,
        labels: req.labels,
    }
}

fn text(chunk: ContentChunk) -> String {
    match chunk.content.and_then(|c| c.block) {
        Some(content_block::Block::Text(text)) => text,
        _ => String::new(),
    }
}

pub async fn execute(
    client: &Service,
    owner: &str,
    e: &Execution,
    step: &Step,
    deadline: Instant,
) -> AttemptResult<Response> {
    let r = &e.run;
    let a = step.latest();
    let manager = step.kind == Kind::Manager;
    let invalid = "Invalid SandCrew continuation.";
    let followup = step.kind == Kind::CrewSend;
    let mut followup_id = String::new();
    let mut spec = match step.kind {
        Kind::Manager => payload::Agent {
            prompt: r.prompt(),
            permission_mode: Some(payload::Permission::ReadOnly),
            ..Default::default()
        },
        Kind::CrewSend => {
            let msg: payload::Send =
                serde_json::from_str(step.payload.as_ref().ok_or(invalid)?.get())
                    .map_err(|_| invalid)?;
            followup_id = msg.session_id.to_lowercase();
            payload::Agent {
                prompt: msg.text,
                ..Default::default()
            }
        }
        _ => serde_json::from_str(step.payload.as_ref().ok_or(invalid)?.get())
            .map_err(|_| invalid)?,
    };
    let prompt = &spec.prompt;
    if prompt.trim().is_empty() {
        return Err("A SandCrew step needs a prompt.".into());
    }
    let id = if followup {
        followup_id
    } else if a.session_id.is_empty() && manager {
        r.manager_session_id.clone()
    } else {
        a.session_id.clone()
    };
    let vendor = if let Some(v) = spec.vendor {
        vendor_code(v)
    } else {
        match flow::Vendor::try_from(e.vendor) {
            Ok(flow::Vendor::ClaudeCode) => AgentVendor::ClaudeCode as i32,
            Ok(flow::Vendor::OpenaiCodex) => AgentVendor::OpenaiCodex as i32,
            _ if followup => 0,
            _ => return Err("Specify a SandCrew vendor or a workflow default.".into()),
        }
    };
    let org = e.organization_id.to_lowercase();
    let attached = spec
        .existing_sandbox_id
        .as_deref()
        .unwrap_or_default()
        .to_lowercase();
    let profile = if spec.crew {
        String::new()
    } else {
        e.runner_profile_id.to_lowercase()
    };
    let fallback: Vec<_> = spec
        .fallback_vendors
        .iter()
        .copied()
        .map(vendor_code)
        .collect();
    let mode = match spec.permission_mode {
        Some(payload::Permission::ReadOnly) => PermissionMode::ReadOnly,
        Some(payload::Permission::AutoApprove) => PermissionMode::AutoApprove,
        Some(payload::Permission::Ask) => PermissionMode::Ask,
        None => PermissionMode::Unspecified,
    };
    let mut turn = if let Some(saved) = &a.state {
        if id.is_empty() || !a.session_id.is_empty() && id != a.session_id {
            return Err(invalid.into());
        }
        serde_json::from_str::<Turn>(saved.get()).map_err(|_| invalid)?
    } else if manager && !id.is_empty() {
        let t: Turn = serde_json::from_str(r.manager_state.as_ref().ok_or(invalid)?.get())
            .map_err(|_| invalid)?;
        if t.cursor == 0 {
            return Err(invalid.into());
        }
        t
    } else {
        Turn::default()
    };
    let submitting = if followup {
        turn.followup == Phase::Submit
    } else {
        manager && !id.is_empty() && a.state.is_none()
    };
    let session = if submitting {
        turn.followup = Phase::Observe;
        client
            .poll::<SendMessageResponse>(
                deadline,
                owner,
                "SendMessage",
                SendMessageRequest {
                    organization_id: org.clone(),
                    session_id: id.clone(),
                    client_message_id: a.id.clone(),
                    text: prompt.clone(),
                },
            )
            .await?
            .session
    } else if !id.is_empty() {
        client
            .poll::<GetSessionResponse>(
                deadline,
                owner,
                "GetSession",
                GetSessionRequest {
                    organization_id: org.clone(),
                    session_id: id.clone(),
                },
            )
            .await?
            .session
    } else {
        let role = if manager { "orchestrator" } else { "agent" };
        let sandbox_spec = if profile.is_empty() && attached.is_empty() {
            Some(direct_spec(
                spec.sandbox_spec.take().unwrap_or_default(),
                std::mem::take(&mut spec.workspace_path),
            ))
        } else {
            None
        };
        client
            .poll::<CreateSessionResponse>(
                deadline,
                owner,
                "CreateSession",
                CreateSessionRequest {
                    organization_id: org.clone(),
                    runner_profile_id: profile.clone(),
                    vendor,
                    client_request_id: a.id.clone(),
                    first_message: prompt.clone(),
                    label: if spec.label.is_empty() {
                        format!("SandFlow {role} {}", a.id)
                    } else {
                        spec.label
                    },
                    permission_mode: mode as i32,
                    sandbox_spec,
                    existing_sandbox_id: attached.clone(),
                    workspace_path: spec.workspace_path,
                    session_secret_ids: spec.session_secret_ids,
                    output_schema_json: spec.output_schema_json.clone(),
                    fallback_vendors: fallback.clone(),
                    ..Default::default()
                },
            )
            .await?
            .session
    }
    .ok_or(invalid)?;
    if session.session_id.is_empty()
        || (!id.is_empty() && id != session.session_id)
        || session.owner_user_id != owner
        || session.organization_id != org
        || (!followup
            && (session.runner_profile_id != profile
                || session.vendor != vendor && !fallback.contains(&session.vendor)))
        || (!attached.is_empty() && session.ownsand_sandbox_id != attached)
        || (mode != PermissionMode::Unspecified && session.permission_mode() != mode)
    {
        return Err("SandCrew returned an unexpected session or permission mode.".into());
    }
    let mut res = Response {
        session_id: session.session_id.clone(),
        device_id: session.ownsand_device_id.clone(),
        ..Default::default()
    };
    if !submitting && (a.state.is_some() || followup) {
        let page = client
            .poll::<ListSessionEventsResponse>(
                deadline,
                owner,
                "ListSessionEvents",
                ListSessionEventsRequest {
                    organization_id: org,
                    session_id: id.clone(),
                    after_sequence: turn.cursor,
                    page_size: 100,
                },
            )
            .await?;
        // Persist the tail before sending. A lost SendMessage response must
        // replay the same client ID without skipping its already completed
        // turn.
        let scanning = followup && turn.followup == Phase::Scan;
        use transcript_event::Event;
        for event in page.events {
            if turn.cursor.checked_add(1) != Some(event.sequence) {
                return Err("Incomplete SandCrew transcript.".into());
            }
            turn.cursor = event.sequence;
            if scanning {
                continue;
            }
            match event.event {
                Some(Event::InputRejected(_)) => return Err("SandCrew rejected an input.".into()),
                Some(Event::UserMessageChunk(chunk)) if !turn.started => {
                    let actual = text(chunk);
                    let schema_prompt = !spec.output_schema_json.is_empty()
                        && actual
                            == format!(
                                "Respond with a JSON value matching this JSON \
                                 Schema:\n{}\n\n{prompt}",
                                spec.output_schema_json
                            );
                    if actual != *prompt && !schema_prompt {
                        return Err("SandCrew received another prompt before this turn.".into());
                    }
                    turn.started = true;
                }
                Some(Event::AgentMessageChunk(chunk)) if turn.started => {
                    turn.text.push_str(&text(chunk));
                    if turn.text.len() > 512 << 10 {
                        return Err("SandCrew response exceeded 512 KiB.".into());
                    }
                }
                Some(Event::TurnEnded(end)) => {
                    if !turn.started || end.stop_reason() != StopReason::EndTurn {
                        return Err("SandCrew stopped before completing this turn.".into());
                    }
                    res.output = Some(if manager {
                        serde_json::from_str(turn.text.trim())
                            .map_err(|_| "The manager did not return a JSON decision.")?
                    } else if spec.crew {
                        encode(
                            json!({"text":turn.text,"sessionId":id,"sandboxId":session.ownsand_sandbox_id,"deviceId":session.ownsand_device_id}),
                        )
                    } else {
                        encode(json!({"text":turn.text,"sessionId":id}))
                    });
                    res.state = Some(encode(Turn {
                        cursor: turn.cursor,
                        ..Default::default()
                    }));
                    return Ok(res);
                }
                _ => {}
            }
        }
        if scanning && page.next_sequence == 0 {
            turn.followup = Phase::Submit;
        }
        if page.next_sequence == 0
            && (session.state() == SessionState::Ended || session.resume_wait_expired)
        {
            return Err("SandCrew ended before the turn completed.".into());
        }
    }
    res.pending = true;
    res.state = Some(encode(turn));
    Ok(res)
}
