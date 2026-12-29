// SPDX-License-Identifier: FSL-1.1-ALv2

use std::time::Duration;

use base64::{Engine, engine::general_purpose::STANDARD};
use sandflow_worker::{Execution, Json, Kind, Response, Step, encode, replay};
use serde::{Deserialize, Serialize};
use serde_json::json;
use tokio::time::{Instant, timeout_at};
use uuid::Uuid;

use crate::{
    rpc::{AttemptResult, Call, Code, Error, Retry, RpcResult, Service},
    sand::*,
};

const PATH: &str = "/tmp/workflow.ts";
const INVALID: &str = "Invalid SandRun continuation.";
const INCOMPLETE: &str = "SandRun output was truncated or exceeded its limit.";

// Keep Go's base64 byte slices and distinguish an exit result from a live poll.
#[derive(Serialize, Deserialize, Default)]
#[serde(rename_all = "PascalCase")]
struct State {
    #[serde(rename = "ExecID")]
    exec_id: String,
    attach: bool,
    #[serde(default)]
    interruptions: u8,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    upload: Option<Upload>,
    stdout: Option<String>,
    stderr: Option<String>,
    finished: bool,
    output: Option<Json>,
    error: String,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Upload {
    #[serde(rename = "ID")]
    id: String,
    offset: usize,
}

struct Session<'a> {
    client: &'a Service,
    owner: &'a str,
    org: String,
    id: String,
}
struct Output {
    stdout: Vec<u8>,
    stderr: Vec<u8>,
    limit: usize,
    received_event: bool,
}

impl Output {
    fn append(&mut self, stdout: bool, chunk: DevSessionExecOutput) -> Call<()> {
        let remaining = self
            .limit
            .saturating_sub(self.stdout.len() + self.stderr.len());
        let target = if stdout {
            &mut self.stdout
        } else {
            &mut self.stderr
        };
        let start = usize::try_from(chunk.offset).map_err(|_| INCOMPLETE)?;
        let overlap = target.len().checked_sub(start).ok_or(INCOMPLETE)?;
        let data = &chunk.data[overlap.min(chunk.data.len())..];
        target.extend_from_slice(&data[..data.len().min(remaining)]);
        if data.len() > remaining {
            return Err(INCOMPLETE);
        }
        Ok(())
    }

    fn save(&self, x: &mut State) {
        if self.stdout.len() + self.stderr.len() > 3 << 20 {
            // Re-read a large journal from zero rather than overflow the 5
            // MiB state limit.
            x.stdout = None;
            x.stderr = None;
        } else {
            x.stdout = Some(STANDARD.encode(&self.stdout));
            x.stderr = Some(STANDARD.encode(&self.stderr));
        }
    }
}

impl Session<'_> {
    async fn upload(
        &self,
        program: &[u8],
        upload: &mut Upload,
        deadline: Instant,
    ) -> RpcResult<()> {
        let remaining = program.get(upload.offset..).ok_or(Error::Local(INVALID))?;
        for chunk in remaining.chunks(1 << 20) {
            let end = upload.offset + chunk.len();
            let last = end == program.len();
            let ack = self
                .client
                .before::<WriteDevSessionFileResponse>(
                    deadline,
                    self.owner,
                    "WriteDevSessionFile",
                    WriteDevSessionFileRequest {
                        organization_id: self.org.clone(),
                        dev_session_id: self.id.clone(),
                        write_id: upload.id.clone(),
                        path: PATH.into(),
                        offset: upload.offset as i64,
                        data: chunk.to_vec(),
                        mode: 0o600,
                        r#final: last,
                    },
                )
                .await?;
            if ack.write_id != upload.id
                || ack.offset != upload.offset as i64
                || ack.length != chunk.len() as i64
                || ack.finished != last
                || (last && ack.size_bytes != end as i64)
            {
                return Err(Error::Local("Invalid module upload acknowledgement."));
            }
            upload.offset = end;
        }
        Ok(())
    }

    async fn stream(
        &self,
        deadline: Instant,
        x: &State,
        command: Vec<String>,
        script: bool,
        out: &mut Output,
    ) -> RpcResult<DevSessionExecExited> {
        let mut stream = if x.attach {
            self.client
                .stream(
                    deadline,
                    self.owner,
                    "AttachDevSessionExec",
                    AttachDevSessionExecRequest {
                        organization_id: self.org.clone(),
                        dev_session_id: self.id.clone(),
                        exec_id: x.exec_id.clone(),
                        stdout_offset: out.stdout.len() as i64,
                        stderr_offset: out.stderr.len() as i64,
                    },
                )
                .await?
        } else {
            self.client
                .stream(
                    deadline,
                    self.owner,
                    "ExecDevSession",
                    ExecDevSessionRequest {
                        organization_id: self.org.clone(),
                        dev_session_id: self.id.clone(),
                        exec_id: x.exec_id.clone(),
                        command,
                        timeout: script.then_some(prost_types::Duration {
                            seconds: 30,
                            nanos: 0,
                        }),
                        ..Default::default()
                    },
                )
                .await?
        };
        use dev_session_exec_event::Event;
        loop {
            let event = if x.attach {
                stream
                    .next::<AttachDevSessionExecResponse>()
                    .await?
                    .ok_or(Error::Interrupted)?
                    .event
            } else {
                stream
                    .next::<ExecDevSessionResponse>()
                    .await?
                    .ok_or(Error::Interrupted)?
                    .event
            };
            out.received_event = true;
            match event.and_then(|v| v.event).ok_or(Error::Invalid)? {
                Event::Started(s) if s.exec_id != x.exec_id => return Err(Error::Local(INVALID)),
                Event::Keepalive(_) | Event::Started(_) => {}
                Event::Stdout(chunk) => out.append(true, chunk).map_err(Error::Local)?,
                Event::Stderr(chunk) => out.append(false, chunk).map_err(Error::Local)?,
                Event::OutputTruncated(_) => return Err(Error::Local(INCOMPLETE)),
                Event::Exited(exit) => return Ok(exit),
                Event::Failed(_) | Event::SandboxEnded(_) => {
                    return Err(Error::Local("The command did not exit normally."));
                }
            }
        }
    }

    async fn poll(
        &self,
        e: &Execution,
        step: &Step,
        x: &mut State,
        deadline: Instant,
    ) -> Call<bool> {
        let script = step.kind == Kind::Script;
        let attempt_id = &step.latest().id;
        let command = if script {
            if !x.attach {
                let program = replay::program(&e.run).ok_or(
                    "Cannot prepare the SJE module. Check the async default export and replay \
                     history.",
                )?;
                // OwnSand ages write IDs from creation, so allocate one when
                // the sandbox is ready to upload and retain it across polls.
                let upload = x.upload.get_or_insert_with(|| Upload {
                    id: Uuid::now_v7().to_string(),
                    offset: 0,
                });
                match self.upload(program.as_bytes(), upload, deadline).await {
                    Ok(()) => {}
                    Err(error @ Error::Wire(Code::ResourceExhausted)) => {
                        error.log_pending(attempt_id, "WriteDevSessionFile");
                        return Ok(false);
                    }
                    Err(error) => return Err(error.message()),
                }
            }
            vec!["/usr/local/bin/sje".into(), "run".into(), PATH.into()]
        } else {
            #[derive(Deserialize)]
            struct Command {
                command: Vec<String>,
            }
            let args: Command = serde_json::from_str(step.payload.as_ref().ok_or(INVALID)?.get())
                .map_err(|_| INVALID)?;
            if args.command.first().is_none_or(|s| s.is_empty()) {
                return Err("A command step requires a nonempty argument array.");
            }
            args.command
        };
        let decode = |s: &Option<String>| {
            STANDARD
                .decode(s.as_deref().unwrap_or_default())
                .map_err(|_| INVALID)
        };
        let mut out = Output {
            stdout: decode(&x.stdout)?,
            stderr: decode(&x.stderr)?,
            limit: if script { 4 << 20 } else { 512 << 10 },
            received_event: false,
        };
        let operation = if x.attach {
            "AttachDevSessionExec"
        } else {
            "ExecDevSession"
        };
        let now = Instant::now();
        if deadline <= now {
            return Ok(false);
        }
        let previous = out.stdout.len() + out.stderr.len();
        let stream_deadline = deadline.min(now + Duration::from_secs(5));
        let result = timeout_at(
            stream_deadline,
            self.stream(stream_deadline, x, command, script, &mut out),
        )
        .await;
        if let Ok(Err(error @ Error::Wire(Code::ResourceExhausted))) = result {
            error.log_pending(attempt_id, operation);
            // An explicit rejection can keep start mode. Once the stream
            // delivers events, resume only by attaching to that same exec.
            if out.received_event {
                x.attach = true;
                out.save(x);
            }
            return Ok(false);
        }
        // An open stream can legitimately run for many polls. Bound only
        // repeated early disconnects with no progress.
        let result = match result {
            Ok(Err(error)) if error.interrupted() => {
                if out.stdout.len() + out.stderr.len() == previous {
                    x.interruptions = x.interruptions.saturating_add(1);
                } else {
                    x.interruptions = 0;
                }
                if x.interruptions > 3 {
                    Err(Error::Local(
                        "SandRun could not confirm the command result. Check its effects before \
                         retrying.",
                    ))
                } else {
                    error.log_pending(attempt_id, operation);
                    Err(Error::Interrupted)
                }
            }
            other => {
                x.interruptions = 0;
                match other {
                    Err(_) | Ok(Err(Error::DeadlineExpired)) => Err(Error::Interrupted),
                    Ok(result) => result,
                }
            }
        };
        if matches!(result, Err(Error::Interrupted))
            || (!x.attach && matches!(result, Err(Error::Wire(Code::AlreadyExists))))
        {
            // After rotation or an ambiguous start, only attach to the saved
            // ID.
            x.attach = true;
            out.save(x);
            return Ok(false);
        }
        let code = match &result {
            Ok(DevSessionExecExited {
                status: Some(dev_session_exec_exited::Status::ExitCode(code)),
                ..
            }) => Some(*code),
            _ => None,
        };
        if !script {
            x.output = Some(encode(
                json!({"stdout":String::from_utf8_lossy(&out.stdout),"stderr":String::from_utf8_lossy(&out.stderr),"exitCode":code}),
            ));
        }
        if result.map_err(Error::message)?.timed_out {
            return Err("The command exceeded its time limit.");
        }
        if code.is_none() {
            return Err("The command did not exit normally.");
        }
        if code != Some(0) {
            return Err("The command exited with a nonzero status.");
        }
        if script {
            x.output = Some(replay::decode(&e.run, &out.stdout).ok_or(
                "SJE replay failed. Check the recorded operations and workflow determinism.",
            )?);
        }
        Ok(true)
    }
}

pub async fn execute(
    client: &Service,
    owner: &str,
    e: &Execution,
    step: &Step,
    deadline: Instant,
) -> AttemptResult<Response> {
    let a = step.latest();
    let mut x = if let Some(raw) = &a.state {
        if a.session_id.is_empty() {
            return Err(INVALID.into());
        }
        serde_json::from_str::<State>(raw.get()).map_err(|_| INVALID)?
    } else {
        State::default()
    };
    let org = e.organization_id.to_lowercase();
    let profile = e.runner_profile_id.to_lowercase();
    if x.finished {
        // Cleanup cannot change an already recorded result, even on timeout.
        let delete = client.before::<DeleteDevSessionResponse>(
            deadline.min(Instant::now() + Duration::from_secs(10)),
            owner,
            "DeleteDevSession",
            DeleteDevSessionRequest {
                organization_id: org,
                dev_session_id: a.session_id.clone(),
            },
        );
        if delete.await.is_err() {
            tracing::warn!(attempt_id = a.id, "sandflow_session_cleanup_failed");
        }
        return Ok(Response {
            output: x.output,
            error: x.error,
            ..Default::default()
        });
    }
    let dev = if a.session_id.is_empty() {
        client
            .poll::<CreateDevSessionResponse>(
                deadline,
                owner,
                "CreateDevSession",
                CreateDevSessionRequest {
                    organization_id: org.clone(),
                    runner_profile_id: profile.clone(),
                    label: format!("SandFlow {}", a.id),
                },
                Retry::ResourceRejected,
            )
            .await?
            .dev_session
    } else {
        client
            .poll::<GetDevSessionResponse>(
                deadline,
                owner,
                "GetDevSession",
                GetDevSessionRequest {
                    organization_id: org.clone(),
                    dev_session_id: a.session_id.clone(),
                },
                Retry::Safe,
            )
            .await?
            .dev_session
    }
    .ok_or(INVALID)?;
    if dev.dev_session_id.is_empty()
        || (!a.session_id.is_empty() && dev.dev_session_id != a.session_id)
        || dev.owner_user_id != owner
        || dev.organization_id != org
        || dev.runner_profile_id != profile
    {
        return Err("SandRun returned an unexpected dev session.".into());
    }
    match dev.state() {
        RequestState::Queued
        | RequestState::Starting
        | RequestState::Pausing
        | RequestState::Paused
        | RequestState::ResumeQueued
        | RequestState::Resuming => {}
        RequestState::Running if dev.device_state() == DeviceState::Offline => {}
        RequestState::Running if x.exec_id.is_empty() => x.exec_id = Uuid::now_v7().to_string(),
        RequestState::Running => {
            let session = Session {
                client,
                owner,
                org,
                id: dev.dev_session_id.clone(),
            };
            let result = if dev.guest_os() == GuestOs::Linux {
                session.poll(e, step, &mut x, deadline).await
            } else {
                Err("SandFlow requires a Linux dev session.")
            };
            if result != Ok(false) {
                x.finished = true;
                x.stdout = None;
                x.stderr = None;
                if let Err(error) = result {
                    x.error = error.into();
                }
            }
        }
        _ => return Err("SandRun session ended before the operation completed.".into()),
    }
    Ok(Response {
        session_id: dev.dev_session_id,
        device_id: dev.ownsand_device_id,
        pending: true,
        state: Some(encode(x)),
        ..Default::default()
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn offsets_and_limits_apply_across_reconnects() {
        let mut out = Output {
            stdout: b"abc".to_vec(),
            stderr: vec![],
            limit: 5,
            received_event: false,
        };
        let chunk = |offset, data: &[u8]| DevSessionExecOutput {
            offset,
            data: data.to_vec(),
        };
        out.append(true, chunk(1, b"bcd")).unwrap();
        assert_eq!(out.append(false, chunk(1, b"x")), Err(INCOMPLETE));
        assert_eq!(out.append(false, chunk(0, b"xy")), Err(INCOMPLETE));
        assert_eq!(out.stdout, b"abcd");
        assert_eq!(out.stderr, b"x");
    }
}
