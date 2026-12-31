// SPDX-License-Identifier: FSL-1.1-ALv2

use std::time::Duration as PollDuration;

use base64::{Engine, engine::general_purpose::STANDARD};
use prost::Message;
use sandflow_worker::{Json, replay};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use tokio::time::timeout_at;
use uuid::Uuid;

use super::*;
use crate::rpc::{self, RpcResult};

const PATH: &str = "/tmp/workflow.ts";

#[derive(Serialize, Deserialize)]
struct Operation {
    id: String,
    salt: [u8; 32],
    authorization: String,
    replaces: Option<String>,
}

impl Operation {
    fn new() -> Call<Self> {
        let mut salt = [0; 32];
        getrandom::fill(&mut salt).map_err(|_| "Could not allocate relay binding.")?;
        Ok(Self {
            id: Uuid::now_v7().to_string(),
            salt,
            authorization: Uuid::now_v7().to_string(),
            replaces: None,
        })
    }

    fn binding(&self, sandbox: &str, kind: RelayOperationKind) -> RelayRequestBinding {
        RelayRequestBinding {
            binding_salt: self.salt.to_vec(),
            sandbox_id: sandbox.into(),
            operation_id: self.id.clone(),
            operation_kind: kind as i32,
            ..Default::default()
        }
    }
}

// Save independent upload and exec identities before sending any guest request.
#[derive(Serialize, Deserialize)]
pub(super) struct State {
    operation: Operation,
    upload: Operation,
    offset: usize,
    uploaded: bool,
    attach: bool,
    stdout: String,
    stderr: String,
    offsets: [i64; 2],
    truncated: bool,
    interruptions: u8,
    finished: bool,
    output: Option<Json>,
    error: String,
}

impl State {
    pub(super) fn new() -> Call<Self> {
        Ok(Self {
            operation: Operation::new()?,
            upload: Operation::new()?,
            offset: 0,
            uploaded: false,
            attach: false,
            stdout: String::new(),
            stderr: String::new(),
            offsets: [0, 0],
            truncated: false,
            interruptions: 0,
            finished: false,
            output: None,
            error: String::new(),
        })
    }

    fn pending(&self) -> Response {
        Response {
            pending: true,
            state: Some(encode(self)),
            ..Default::default()
        }
    }
}

#[derive(Default)]
struct Buffers([Vec<u8>; 2]);

impl Buffers {
    fn append(
        &mut self,
        state: &mut State,
        index: usize,
        offset: i64,
        data: &[u8],
        limit: usize,
    ) -> RpcResult<()> {
        if offset != state.offsets[index] {
            return Err(Error::Invalid);
        }
        state.offsets[index] = offset
            .checked_add(data.len() as i64)
            .ok_or(Error::Invalid)?;
        let take = limit
            .saturating_sub(self.0[0].len() + self.0[1].len())
            .min(data.len());
        self.0[index].extend_from_slice(&data[..take]);
        state.truncated |= take < data.len();
        Ok(())
    }

    fn save(&self, state: &mut State) {
        // A near-limit SJE journal exceeds the continuation budget in base64.
        // Attach from zero for that journal, as the SandRun adapter does.
        if self.0[0].len() + self.0[1].len() > 3 << 20 {
            state.stdout.clear();
            state.stderr.clear();
            state.offsets = [0, 0];
            return;
        }
        state.stdout = STANDARD.encode(&self.0[0]);
        state.stderr = STANDARD.encode(&self.0[1]);
    }
}

impl Client<'_> {
    async fn authorize(
        &self,
        op: &mut Operation,
        binding: RelayRequestBinding,
    ) -> RpcResult<Service> {
        let req = AuthorizeRelayRequest {
            organization_id: self.org.clone(),
            sandbox_id: binding.sandbox_id.clone(),
            operation_kind: binding.operation_kind,
            operation_id: op.id.clone(),
            request_digest: Sha256::digest(binding.encode_to_vec()).to_vec(),
            authorization_id: op.authorization.clone(),
            replaces_grant_id: op.replaces.clone(),
        };
        let grant = self
            .api
            .before::<AuthorizeRelayResponse>(
                self.deadline,
                self.owner,
                "delino.ownsand.v1.DataPathService/AuthorizeRelay",
                req,
            )
            .await?;
        // Reuse the authorization ID across polls. Replace expiring grants
        // without allocating an extra slot on the device.
        if grant.expires_in.is_some_and(|ttl| ttl.seconds < 45) {
            op.replaces = Some(grant.grant_id);
            op.authorization = Uuid::now_v7().to_string();
            return Err(Error::Interrupted);
        }
        self.api
            .relay(&grant.relay_origin, grant.grant_id)
            .map_err(Error::Local)
    }

    async fn write(
        &self,
        state: &mut State,
        id: &str,
        path: &str,
        data: &[u8],
        mode: u32,
    ) -> RpcResult<()> {
        let mut binding = state.upload.binding(id, RelayOperationKind::WriteFile);
        binding.path = path.into();
        let service = self.authorize(&mut state.upload, binding).await?;
        loop {
            let offset = state.offset;
            let end = (offset + (1 << 20)).min(data.len());
            let last = end == data.len();
            let request = WriteFileRequest {
                organization_id: self.org.clone(),
                sandbox_id: id.into(),
                write_id: state.upload.id.clone(),
                path: if offset == 0 {
                    path.into()
                } else {
                    String::new()
                },
                binding_salt: if offset == 0 {
                    state.upload.salt.to_vec()
                } else {
                    vec![]
                },
                offset: offset as i64,
                data: data.get(offset..end).ok_or(Error::Invalid)?.to_vec(),
                finish: last.then_some(WriteFileFinish {
                    size_bytes: end as i64,
                    mode,
                }),
            };
            let ack = service
                .before::<WriteFileResponse>(self.deadline, self.owner, "WriteFile", request)
                .await?;
            if ack.write_id != state.upload.id
                || ack.offset != offset as i64
                || ack.length != (end - offset) as i64
                || ack.finished != last
                || last && ack.size_bytes != end as i64
            {
                return Err(Error::Invalid);
            }
            state.offset = end;
            if last {
                state.uploaded = true;
                return Ok(());
            }
        }
    }

    async fn read(
        &self,
        state: &mut State,
        buffers: &mut Buffers,
        r: payload::Read,
    ) -> RpcResult<Json> {
        let id = r.sandbox_id.to_lowercase();
        let mut binding = state.operation.binding(&id, RelayOperationKind::ReadFile);
        binding.path = r.path.clone();
        let service = self.authorize(&mut state.operation, binding).await?;
        let mut stream = service
            .stream(
                self.deadline,
                self.owner,
                "ReadFile",
                ReadFileRequest {
                    organization_id: self.org.clone(),
                    sandbox_id: id,
                    read_id: state.operation.id.clone(),
                    path: r.path,
                    binding_salt: state.operation.salt.to_vec(),
                    offset: state.offsets[0],
                },
            )
            .await?;
        use file_read_event::Event;
        loop {
            let event = stream
                .next::<ReadFileResponse>()
                .await?
                .ok_or(Error::Interrupted)?
                .event
                .and_then(|e| e.event)
                .ok_or(Error::Invalid)?;
            match event {
                Event::Accepted(_) | Event::Keepalive(_) => {}
                Event::End(end) if end.size_bytes == state.offsets[0] => break,
                Event::End(_) => return Err(Error::Invalid),
                Event::Chunk(chunk) => {
                    buffers.append(state, 0, chunk.offset, &chunk.data, payload::OUTPUT_LIMIT)?;
                    if state.truncated {
                        break;
                    }
                }
            }
        }
        Ok(encode(
            json!({"content":String::from_utf8_lossy(&buffers.0[0]),"truncated":state.truncated}),
        ))
    }

    async fn exec(
        &self,
        state: &mut State,
        buffers: &mut Buffers,
        args: payload::Exec,
        limit: usize,
    ) -> RpcResult<i64> {
        let id = args.sandbox_id.to_lowercase();
        let mut binding = state.operation.binding(&id, RelayOperationKind::Exec);
        binding.command = args.argv;
        binding.timeout = args
            .timeout_seconds
            .map(|seconds| duration(u64::from(seconds) * 1000));
        binding.working_directory = args.cwd;
        // BTreeMap iteration supplies the byte-sorted entries required by
        // OwnSand.
        binding.env = args
            .env
            .iter()
            .map(|(k, v)| EnvironmentEntry {
                key: k.clone(),
                value: v.clone(),
            })
            .collect();
        let service = self
            .authorize(&mut state.operation, binding.clone())
            .await?;
        let attach = state.attach;
        let mut stream = if attach {
            service
                .stream(
                    self.deadline,
                    self.owner,
                    "AttachExec",
                    AttachExecRequest {
                        organization_id: self.org.clone(),
                        sandbox_id: id,
                        exec_id: state.operation.id.clone(),
                        stdout_offset: state.offsets[0],
                        stderr_offset: state.offsets[1],
                    },
                )
                .await?
        } else {
            service
                .stream(
                    self.deadline,
                    self.owner,
                    "Exec",
                    ExecRequest {
                        organization_id: self.org.clone(),
                        sandbox_id: id,
                        exec_id: state.operation.id.clone(),
                        command: binding.command,
                        working_directory: binding.working_directory,
                        env: args.env.into_iter().collect(),
                        timeout: binding.timeout,
                        binding_salt: binding.binding_salt,
                    },
                )
                .await?
        };
        use exec_event::Event;
        loop {
            let event = if attach {
                stream
                    .next::<AttachExecResponse>()
                    .await?
                    .ok_or(Error::Interrupted)?
                    .event
            } else {
                stream
                    .next::<ExecResponse>()
                    .await?
                    .ok_or(Error::Interrupted)?
                    .event
            };
            let event = event.and_then(|e| e.event).ok_or(Error::Invalid)?;
            state.attach = true;
            match event {
                Event::Started(s) if s.exec_id != state.operation.id => return Err(Error::Invalid),
                Event::Started(_) | Event::Accepted(_) | Event::Keepalive(_) => {}
                Event::Paused(_) => return Err(Error::DeadlineExpired),
                Event::Stdout(chunk) => {
                    buffers.append(state, 0, chunk.offset, &chunk.data, limit)?
                }
                Event::Stderr(chunk) => {
                    buffers.append(state, 1, chunk.offset, &chunk.data, limit)?
                }
                Event::OutputTruncated(t) => {
                    if t.stdout_offset < state.offsets[0] || t.stderr_offset < state.offsets[1] {
                        return Err(Error::Invalid);
                    }
                    state.truncated = true;
                    state.offsets = [t.stdout_offset, t.stderr_offset];
                }
                Event::Exited(exit) => {
                    if exit.timed_out {
                        return Err(Error::Local("The command exceeded its time limit."));
                    }
                    return match exit.status {
                        Some(exec_exited::Status::ExitCode(code)) => Ok(code),
                        _ => Err(Error::Local("The command did not exit normally.")),
                    };
                }
                Event::Failed(_) | Event::SandboxEnded(_) => {
                    return Err(Error::Local("OwnSand execution failed."));
                }
            }
        }
    }

    async fn poll(
        &self,
        e: &Execution,
        step: &Step,
        state: &mut State,
        buffers: &mut Buffers,
    ) -> RpcResult<Json> {
        let id = &step.latest().session_id;
        let script = step.kind == Kind::Script;
        let args = match step.kind {
            Kind::SandboxReadFile => {
                return self
                    .read(state, buffers, payload(step).map_err(Error::Local)?)
                    .await;
            }
            Kind::SandboxWriteFile => {
                let w = payload::<payload::Write>(step).map_err(Error::Local)?;
                self.write(
                    state,
                    &w.sandbox_id.to_lowercase(),
                    &w.path,
                    w.content.as_bytes(),
                    w.mode.unwrap_or(0o600),
                )
                .await?;
                return Ok(encode(json!({"bytesWritten":state.offset})));
            }
            Kind::SandboxExec => payload(step).map_err(Error::Local)?,
            Kind::Command | Kind::Script => {
                #[derive(Deserialize)]
                struct Command {
                    command: Vec<String>,
                }
                let argv = if script {
                    if !state.uploaded {
                        let program = replay::program(&e.run)
                            .ok_or(Error::Local("Invalid SJE program or replay history."))?;
                        self.write(state, id, PATH, program.as_bytes(), 0o600)
                            .await?;
                    }
                    vec!["/usr/local/bin/sje".into(), "run".into(), PATH.into()]
                } else {
                    payload::<Command>(step).map_err(Error::Local)?.command
                };
                payload::Exec {
                    sandbox_id: id.clone(),
                    argv,
                    cwd: String::new(),
                    env: Default::default(),
                    timeout_seconds: script.then_some(30),
                    max_output_bytes: None,
                }
            }
            _ => return Err(Error::Invalid),
        };
        let limit = if script {
            4 << 20
        } else {
            args.max_output_bytes
                .unwrap_or(payload::OUTPUT_LIMIT)
                .min(payload::OUTPUT_LIMIT)
        };
        let result = self.exec(state, buffers, args, limit).await;
        if script {
            if result? != 0 || state.truncated {
                return Err(Error::Local("SJE failed or exceeded its output limit."));
            }
            return replay::decode(&e.run, &buffers.0[0]).ok_or(Error::Local(
                "SJE replay failed. Check workflow determinism.",
            ));
        }
        let mut value = json!({"exitCode":result.as_ref().ok(),"stdout":String::from_utf8_lossy(&buffers.0[0]),"stderr":String::from_utf8_lossy(&buffers.0[1])});
        if step.kind == Kind::SandboxExec {
            value["truncated"] = json!(state.truncated);
        }
        let output = encode(value);
        let code = match result {
            Ok(code) => code,
            Err(err) => {
                state.output = Some(output);
                return Err(err);
            }
        };
        if step.kind == Kind::Command && (code != 0 || state.truncated) {
            state.output = Some(output);
            return Err(Error::Local("Command failed or exceeded its output limit."));
        }
        Ok(output)
    }

    pub(super) async fn relay(&self, e: &Execution, step: &Step) -> AttemptResult<Response> {
        let a = step.latest();
        let Some(saved) = &a.state else {
            return Ok(State::new()?.pending());
        };
        let mut state: State = serde_json::from_str(saved.get()).map_err(|_| INVALID)?;
        let disposable = matches!(step.kind, Kind::Script | Kind::Command);
        if state.finished && disposable {
            // The outcome is durable before we release the disposable guest.
            let delete = DeleteSandboxRequest {
                organization_id: self.org.clone(),
                sandbox_id: a.session_id.clone(),
            };
            if self
                .api
                .before::<DeleteSandboxResponse>(
                    self.deadline,
                    self.owner,
                    "delino.ownsand.v1.SandboxService/DeleteSandbox",
                    delete,
                )
                .await
                .is_err()
            {
                tracing::warn!(attempt_id = a.id, "sandflow_session_cleanup_failed");
            }
            return Ok(Response {
                output: state.output,
                error: state.error,
                ..Default::default()
            });
        }
        let mut buffers = Buffers([
            STANDARD.decode(&state.stdout).map_err(|_| INVALID)?,
            STANDARD.decode(&state.stderr).map_err(|_| INVALID)?,
        ]);
        let before = state.offsets;
        let deadline = self
            .deadline
            .min(Instant::now() + PollDuration::from_secs(5));
        let poll = Client {
            api: self.api,
            owner: self.owner,
            org: self.org.clone(),
            deadline,
        };
        let result = timeout_at(deadline, poll.poll(e, step, &mut state, &mut buffers))
            .await
            .unwrap_or(Err(Error::DeadlineExpired));
        match result {
            Err(err)
                if rpc::retryable_poll(err)
                    || matches!(err, Error::Interrupted | Error::DeadlineExpired) =>
            {
                err.log_pending(&a.id, "OwnSand");
                if err.interrupted() && state.offsets == before {
                    state.interruptions = state.interruptions.saturating_add(1);
                } else {
                    state.interruptions = 0
                }
                if state.interruptions <= 3 {
                    buffers.save(&mut state);
                    state.output = None;
                    return Ok(state.pending());
                }
                state.error = "OwnSand could not confirm the operation result.".into();
            }
            Err(err) => state.error = err.message().into(),
            Ok(value) => state.output = Some(value),
        }
        if disposable {
            state.finished = true;
            state.stdout.clear();
            state.stderr.clear();
            return Ok(state.pending());
        }
        Ok(Response {
            output: state.output,
            error: state.error,
            ..Default::default()
        })
    }
}
