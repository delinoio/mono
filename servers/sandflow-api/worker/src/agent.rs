// SPDX-License-Identifier: FSL-1.1-ALv2

use sandflow_worker::{Execution, Kind, Response, Step, encode};
use serde::{Deserialize, Serialize};
use serde_json::json;
use tokio::time::Instant;

use crate::{
    crew::*,
    flow,
    rpc::{AttemptResult, Retry, Service},
};

#[derive(Default, Serialize, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Turn {
    cursor: u64,
    started: bool,
    text: String,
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
    let prompt = if manager {
        r.prompt()
    } else {
        #[derive(Deserialize)]
        struct Prompt {
            prompt: String,
        }
        serde_json::from_str::<Prompt>(step.payload.as_ref().ok_or("Missing prompt.")?.get())
            .map_err(|_| "Invalid prompt.")?
            .prompt
    };
    if prompt.trim().is_empty() {
        return Err("A SandCrew step needs a prompt.".into());
    }
    let id = if a.session_id.is_empty() && manager {
        &r.manager_session_id
    } else {
        &a.session_id
    };
    let vendor = match flow::Vendor::try_from(e.vendor) {
        Ok(flow::Vendor::ClaudeCode) => AgentVendor::ClaudeCode,
        Ok(flow::Vendor::OpenaiCodex) => AgentVendor::OpenaiCodex,
        _ => return Err("Invalid agent vendor.".into()),
    } as i32;
    let org = e.organization_id.to_lowercase();
    let profile = e.runner_profile_id.to_lowercase();
    let invalid = "Invalid SandCrew continuation.";
    let mut turn = Turn::default();
    let session = if let Some(saved) = &a.state {
        if id.is_empty() {
            return Err(invalid.into());
        }
        turn = serde_json::from_str(saved.get()).map_err(|_| invalid)?;
        client
            .poll::<GetSessionResponse>(
                deadline,
                owner,
                "GetSession",
                GetSessionRequest {
                    organization_id: org.clone(),
                    session_id: id.clone(),
                },
                Retry::Safe,
            )
            .await?
            .session
    } else if !id.is_empty() {
        turn = serde_json::from_str(r.manager_state.as_ref().ok_or(invalid)?.get())
            .map_err(|_| invalid)?;
        if !manager || turn.cursor == 0 {
            return Err(invalid.into());
        }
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
                Retry::Safe,
            )
            .await?
            .session
    } else {
        let role = if manager { "orchestrator" } else { "agent" };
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
                    label: format!("SandFlow {role} {}", a.id),
                    permission_mode: if manager {
                        PermissionMode::ReadOnly as i32
                    } else {
                        0
                    },
                    ..Default::default()
                },
                Retry::Safe,
            )
            .await?
            .session
    }
    .ok_or(invalid)?;
    if session.session_id.is_empty()
        || (!id.is_empty() && *id != session.session_id)
        || session.owner_user_id != owner
        || session.organization_id != org
        || session.runner_profile_id != profile
        || session.vendor != vendor
        || (manager && session.permission_mode() != PermissionMode::ReadOnly)
    {
        return Err("SandCrew returned an unexpected session or permission mode.".into());
    }
    let mut res = Response {
        session_id: session.session_id.clone(),
        device_id: session.ownsand_device_id.clone(),
        ..Default::default()
    };
    if a.state.is_some() {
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
                Retry::Safe,
            )
            .await?;
        use transcript_event::Event;
        for event in page.events {
            if turn.cursor.checked_add(1) != Some(event.sequence) {
                return Err("Incomplete SandCrew transcript.".into());
            }
            turn.cursor = event.sequence;
            match event.event {
                Some(Event::InputRejected(_)) => return Err("SandCrew rejected an input.".into()),
                Some(Event::UserMessageChunk(chunk)) if !turn.started => {
                    if text(chunk) != prompt {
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
