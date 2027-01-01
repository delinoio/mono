// SPDX-License-Identifier: FSL-1.1-ALv2

use std::{
    io::{BufRead, BufReader, Read, Write},
    net::TcpListener,
    thread,
};

use chrono::Utc;
use sandflow_worker::{Definition, Execution, Kind, Mode, Run, Status, encode};
use serde_json::{Value, json};

use super::*;
use crate::{agent, crew as c, own as o, ownsand};

const ID: &str = "0191baab-7179-75ec-a104-9cc1645730ca";
const ORG: &str = "0191baab-7179-75ec-a104-9cc1645730bf";

struct Reply {
    method: &'static str,
    stream: bool,
    body: Vec<u8>,
}
fn unary(method: &'static str, msg: impl Message) -> Reply {
    Reply {
        method,
        stream: false,
        body: msg.encode_to_vec(),
    }
}
fn stream(method: &'static str, events: Vec<impl Message>) -> Reply {
    let mut body = vec![];
    for event in events {
        body.push(0);
        body.extend_from_slice(&(event.encoded_len() as u32).to_be_bytes());
        event.encode(&mut body).unwrap();
    }
    body.extend_from_slice(b"\x02\0\0\0\x02{}");
    Reply {
        method,
        stream: true,
        body,
    }
}

// Serve real Connect envelopes and record protobuf requests on a loopback
// socket.
fn fixture(replies: Vec<Reply>, crew: bool) -> (Service, thread::JoinHandle<Vec<Vec<u8>>>) {
    let _ = sandflow_worker::rustls_provider::install_default();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let origin = format!("http://{}/", listener.local_addr().unwrap());
    let clients = Clients::from_env(Client::builder().no_proxy().build().unwrap(), |key| {
        Some(match key {
            "LOGTO_M2M_CLIENT_SECRET" | "LOGTO_M2M_CLIENT_ID" => "fixture".into(),
            _ => origin.clone(),
        })
    })
    .unwrap();
    let service = if crew { clients.crew } else { clients.own };
    let handle = thread::spawn(move || {
        let mut requests = vec![];
        let token = Reply {
            method: "/",
            stream: false,
            body: br#"{"access_token":"delegated","expires_in":3600,"token_type":"Bearer"}"#
                .to_vec(),
        };
        for mut reply in std::iter::once(token).chain(replies) {
            let mut reader = BufReader::new(listener.accept().unwrap().0);
            let mut head = String::new();
            loop {
                assert!(reader.read_line(&mut head).unwrap() > 0);
                if head.ends_with("\r\n\r\n") {
                    break;
                }
            }
            let head = head.to_lowercase();
            let path = head.split_whitespace().nth(1).unwrap();
            assert!(
                path.ends_with(&reply.method.to_lowercase()),
                "{path} expected {}",
                reply.method
            );
            let length = head
                .lines()
                .find_map(|l| l.strip_prefix("content-length: "))
                .unwrap()
                .parse()
                .unwrap();
            let mut request = vec![0; length];
            reader.read_exact(&mut request).unwrap();
            let media = if path == "/" {
                let form = String::from_utf8(request).unwrap();
                assert!(form.contains(if crew {
                    "sandcrew%3Aact-for-user"
                } else {
                    "ownsand%3Aact-for-user"
                }));
                "application/json"
            } else {
                assert!(
                    head.contains("delino-acting-user: owner\r\n")
                        && head.contains("authorization: bearer delegated\r\n")
                );
                if path.contains(".relayservice/") {
                    assert!(head.contains("ownsand-relay-grant-id: grant\r\n"))
                }
                if reply.stream {
                    request.drain(..5);
                }
                if reply.method == "/WriteFile" {
                    let msg = o::WriteFileRequest::decode(&request[..]).unwrap();
                    reply.body = o::WriteFileResponse {
                        write_id: msg.write_id,
                        offset: msg.offset,
                        length: msg.data.len() as i64,
                        finished: true,
                        size_bytes: msg.finish.unwrap().size_bytes,
                    }
                    .encode_to_vec();
                }
                requests.push(request);
                if reply.stream {
                    "application/connect+proto"
                } else {
                    "application/proto"
                }
            };
            let mut socket = reader.into_inner();
            write!(
                socket,
                "HTTP/1.1 200 OK\r\nContent-Type: {media}\r\nContent-Length: {}\r\nConnection: \
                 close\r\n\r\n",
                reply.body.len()
            )
            .unwrap();
            let sent = socket.write_all(&reply.body);
            // The client closes the connection without reading a response that
            // is above its limit.
            assert!(sent.is_ok() || reply.body.len() > 8 << 20);
        }
        requests
    });
    (service, handle)
}

async fn drive(kind: Kind, payload: Value, replies: Vec<Reply>) -> (Value, Vec<Vec<u8>>) {
    let (step, requests) = drive_step(kind, payload, replies, Status::Succeeded).await;
    (
        serde_json::from_str(step.result.unwrap().get()).unwrap(),
        requests,
    )
}

async fn drive_step(
    kind: Kind,
    payload: Value,
    replies: Vec<Reply>,
    expected: Status,
) -> (sandflow_worker::Step, Vec<Vec<u8>>) {
    let crew = matches!(kind, Kind::Agent | Kind::CrewSend);
    let (api, server) = fixture(replies, crew);
    let now = Utc::now();
    let mut run = Run::new(
        ID.into(),
        Definition {
            mode: Mode::Typescript,
            source: "export default async ()=>{}".into(),
            constraints: String::new(),
            allow_delegation: false,
        },
        String::new(),
        now,
    );
    run.consume(
        0,
        sandflow_worker::Response {
            output: Some(encode(
                json!({"steps":[{"kind":kind,"name":"test","ordinal":1,"payload":payload}]}),
            )),
            ..Default::default()
        },
        now,
    );
    let mut e = Execution {
        run,
        organization_id: ORG.into(),
        runner_profile_id: String::new(),
        vendor: 0,
        memory_revision: 0,
    };
    for _ in 0..10 {
        let step = &e.run.steps[1];
        let deadline = Instant::now() + Duration::from_secs(3);
        let result = if crew {
            agent::execute(&api, "owner", &e, step, deadline).await
        } else {
            ownsand::execute(&api, "owner", &e, step, deadline).await
        };
        let response = result.unwrap_or_else(|err| err.response(step.latest()));
        e.run.consume(1, response, now);
        e = serde_json::from_str(encode(&e).get()).unwrap();
        if matches!(e.run.steps[1].status, Status::Succeeded | Status::Paused) {
            let step = e.run.steps.remove(1);
            assert_eq!(step.status, expected, "{}", step.error);
            return (step, server.join().unwrap());
        }
    }
    panic!("operation did not complete")
}

fn grant() -> Reply {
    unary(
        "/AuthorizeRelay",
        o::AuthorizeRelayResponse {
            grant_id: "grant".into(),
            ..Default::default()
        },
    )
}
fn sandbox(state: o::SandboxState) -> Option<o::Sandbox> {
    Some(o::Sandbox {
        organization_id: ORG.into(),
        sandbox_id: ID.into(),
        device_id: "device".into(),
        state: state as i32,
        guest_os: o::GuestOs::Linux as i32,
        ..Default::default()
    })
}
fn get(state: o::SandboxState) -> Reply {
    unary(
        "/GetSandbox",
        o::GetSandboxResponse {
            sandbox: sandbox(state),
        },
    )
}

#[tokio::test]
async fn queued_resource_lifecycle() {
    use o::SandboxState::*;
    let handle = json!({"sandboxId":ID});
    let (devices, _) = drive(
        Kind::DevicesList,
        json!({}),
        vec![unary(
            "/ListDevices",
            o::ListDevicesResponse {
                devices: vec![o::Device {
                    device_id: "device".into(),
                    organization_id: ORG.into(),
                    new_work_paused: true,
                    ..Default::default()
                }],
                ..Default::default()
            },
        )],
    )
    .await;
    assert_eq!(devices[0]["newWorkPaused"], true);
    let (created,requests)=drive(Kind::SandboxProvision,json!({"guestOs":"linux","placement":{"arch":"arm64"},"vcpu":4,"maxQueueWaitMs":2150,"priority":"high"}),vec![unary("/CreateSandbox",o::CreateSandboxResponse{sandbox:sandbox(Queued)}),get(Running)]).await;
    assert_eq!(created["sandboxId"], ID);
    let req = o::CreateSandboxRequest::decode(&requests[0][..]).unwrap();
    assert_eq!(req.priority(), o::SandboxPriority::High);
    assert_eq!(req.resources.unwrap().vcpu_count, 4);
    assert_eq!(req.max_queue_wait.unwrap().nanos, 150_000_000);
    assert_eq!(req.placement.unwrap().arch, Some(o::Arch::Arm64 as i32));
    let snap = |state| {
        Some(o::Snapshot {
            snapshot_id: "snapshot".into(),
            organization_id: ORG.into(),
            source_sandbox_id: ID.into(),
            state,
            ..Default::default()
        })
    };
    let (snapshot, _) = drive(
        Kind::SandboxSnapshot,
        handle.clone(),
        vec![
            unary(
                "/CreateSnapshot",
                o::CreateSnapshotResponse {
                    snapshot: snap(o::SnapshotState::Creating as i32),
                },
            ),
            unary(
                "/GetSnapshot",
                o::GetSnapshotResponse {
                    snapshot: snap(o::SnapshotState::Ready as i32),
                },
            ),
        ],
    )
    .await;
    assert_eq!(snapshot["snapshotId"], "snapshot");
    drive(
        Kind::SandboxPause,
        handle.clone(),
        vec![
            get(Running),
            unary(
                "/PauseSandbox",
                o::PauseSandboxResponse {
                    sandbox: sandbox(Paused),
                },
            ),
        ],
    )
    .await;
    drive(
        Kind::SandboxResume,
        handle.clone(),
        vec![
            get(Paused),
            unary(
                "/ResumeSandbox",
                o::ResumeSandboxResponse {
                    sandbox: sandbox(Running),
                },
            ),
        ],
    )
    .await;
    drive(
        Kind::SandboxRelease,
        handle,
        vec![
            get(Running),
            unary(
                "/DeleteSandbox",
                o::DeleteSandboxResponse {
                    sandbox: sandbox(Deleting),
                },
            ),
            get(Deleted),
        ],
    )
    .await;
}

#[tokio::test]
async fn release_retries_pending_deletion_across_polls() {
    use o::SandboxState::{Deleted, Deleting};
    let delete = |state| {
        unary(
            "/DeleteSandbox",
            o::DeleteSandboxResponse {
                sandbox: sandbox(state),
            },
        )
    };
    let (_, requests) = drive(
        Kind::SandboxRelease,
        json!({"sandboxId":ID}),
        vec![
            get(Deleting),
            delete(Deleting),
            get(Deleting),
            delete(Deleted),
        ],
    )
    .await;
    assert_eq!(requests[1], requests[3]);
    let request = o::DeleteSandboxRequest::decode(&requests[3][..]).unwrap();
    assert_eq!(request.organization_id, ORG);
    assert_eq!(request.sandbox_id, ID);
}

#[tokio::test]
async fn relay_reconnects_without_restarting_and_bounds_output() {
    use o::exec_event::Event;
    let event = |e| Some(o::ExecEvent { event: Some(e) });
    let (value, requests) = drive(
        Kind::SandboxExec,
        json!({"sandboxId":ID,"argv":["echo","ok"],"env":{"B":"2","A":"1"},"maxOutputBytes":3}),
        vec![
            grant(),
            stream(
                "/Exec",
                vec![o::ExecResponse {
                    event: event(Event::Stdout(o::ExecOutput {
                        offset: 0,
                        data: b"ab".to_vec(),
                    })),
                }],
            ),
            grant(),
            stream(
                "/AttachExec",
                vec![
                    o::AttachExecResponse {
                        event: event(Event::Stdout(o::ExecOutput {
                            offset: 2,
                            data: b"cd".to_vec(),
                        })),
                    },
                    o::AttachExecResponse {
                        event: event(Event::Exited(o::ExecExited {
                            status: Some(o::exec_exited::Status::ExitCode(7)),
                            ..Default::default()
                        })),
                    },
                ],
            ),
        ],
    )
    .await;
    assert_eq!(
        value,
        json!({"stdout":"abc","stderr":"","exitCode":7,"truncated":true})
    );
    assert_eq!(requests[0], requests[2]);
    let req = o::ExecRequest::decode(&requests[1][..]).unwrap();
    let attach = o::AttachExecRequest::decode(&requests[3][..]).unwrap();
    assert_eq!(attach.exec_id, req.exec_id);
    assert_eq!(attach.stdout_offset, 2);
    assert_eq!(req.binding_salt.len(), 32);
}

#[tokio::test]
async fn timed_out_exec_keeps_bounded_attempt_output() {
    use o::exec_event::Event;
    let event = |e| o::ExecResponse {
        event: Some(o::ExecEvent { event: Some(e) }),
    };
    let (step, _) = drive_step(
        Kind::SandboxExec,
        json!({"sandboxId":ID,"argv":["build"],"maxOutputBytes":5}),
        vec![
            grant(),
            stream(
                "/Exec",
                vec![
                    event(Event::Stdout(o::ExecOutput {
                        offset: 0,
                        data: b"ab".to_vec(),
                    })),
                    event(Event::Stderr(o::ExecOutput {
                        offset: 0,
                        data: b"error".to_vec(),
                    })),
                    event(Event::Exited(o::ExecExited {
                        timed_out: true,
                        ..Default::default()
                    })),
                ],
            ),
        ],
        Status::Paused,
    )
    .await;
    assert_eq!(step.latest().error, "The command exceeded its time limit.");
    assert!(step.result.is_none());
    let output = step
        .latest()
        .output
        .as_ref()
        .expect("saved exec diagnostics");
    assert_eq!(
        serde_json::from_str::<Value>(output.get()).unwrap(),
        json!({"stdout":"ab","stderr":"err","exitCode":null,"truncated":true})
    );
}

#[tokio::test]
async fn file_read_resumes_the_same_snapshot() {
    use o::file_read_event::Event;
    let chunk = |e| o::ReadFileResponse {
        event: Some(o::FileReadEvent { event: Some(e) }),
    };
    let (value, requests) = drive(
        Kind::SandboxReadFile,
        json!({"sandboxId":ID,"path":"/test"}),
        vec![
            grant(),
            stream(
                "/ReadFile",
                vec![chunk(Event::Chunk(o::FileChunk {
                    offset: 0,
                    data: vec![0xc3],
                }))],
            ),
            grant(),
            stream(
                "/ReadFile",
                vec![
                    chunk(Event::Chunk(o::FileChunk {
                        offset: 1,
                        data: vec![0xa9],
                    })),
                    chunk(Event::End(o::FileReadEnd { size_bytes: 2 })),
                ],
            ),
        ],
    )
    .await;
    assert_eq!(value, json!({"content":"é","truncated":false}));
    let mut first = o::ReadFileRequest::decode(&requests[1][..]).unwrap();
    first.offset = 1;
    assert_eq!(first, o::ReadFileRequest::decode(&requests[3][..]).unwrap());
}

fn crew_session() -> Option<c::Session> {
    Some(c::Session {
        organization_id: ORG.into(),
        owner_user_id: "owner".into(),
        session_id: ID.into(),
        vendor: c::AgentVendor::OpenaiCodex as i32,
        ownsand_device_id: "device".into(),
        ownsand_sandbox_id: ID.into(),
        ..Default::default()
    })
}
fn events(after: u64, text: &str) -> Reply {
    events_with_tools(after, text, 0)
}
// One page with a completed turn that holds `tools` tool events of 3 MiB each.
fn events_with_tools(after: u64, text: &str, tools: usize) -> Reply {
    use c::transcript_event::Event;
    let chunk = |s: &str| c::ContentChunk {
        content: Some(c::ContentBlock {
            block: Some(c::content_block::Block::Text(s.into())),
        }),
        ..Default::default()
    };
    let tool = Event::ToolCall(c::ToolCall {
        raw_output: "x".repeat(3 << 20),
        ..Default::default()
    });
    let events = std::iter::once(Event::UserMessageChunk(chunk("hello")))
        .chain(std::iter::repeat_n(tool, tools))
        .chain([
            Event::AgentMessageChunk(chunk(text)),
            Event::TurnEnded(c::TurnEnded {
                stop_reason: c::StopReason::EndTurn as i32,
            }),
        ])
        .enumerate()
        .map(|(i, event)| c::TranscriptEvent {
            sequence: after + i as u64 + 1,
            event: Some(event),
            ..Default::default()
        })
        .collect();
    unary(
        "/ListSessionEvents",
        c::ListSessionEventsResponse {
            events,
            next_sequence: 0,
        },
    )
}

#[tokio::test]
async fn direct_attached_and_followup_turns() {
    let get = || {
        unary(
            "/GetSession",
            c::GetSessionResponse {
                session: crew_session(),
            },
        )
    };
    for attach in [false, true] {
        let mut spec = json!({"crew":true,"vendor":"openai_codex","prompt":"hello","workspacePath":"/work","outputSchemaJson":"{}","sessionSecretIds":[ID],"fallbackVendors":["claude_code"]});
        if attach {
            spec["existingSandboxId"] = json!(ID)
        } else {
            spec["sandboxSpec"] = json!({"memoryMib":8192})
        }
        let (value, requests) = drive(
            Kind::Agent,
            spec,
            vec![
                unary(
                    "/CreateSession",
                    c::CreateSessionResponse {
                        session: crew_session(),
                    },
                ),
                get(),
                events(0, "answer"),
            ],
        )
        .await;
        assert_eq!(
            value,
            json!({"text":"answer","sessionId":ID,"deviceId":"device","sandboxId":ID})
        );
        let req = c::CreateSessionRequest::decode(&requests[0][..]).unwrap();
        assert_eq!(req.output_schema_json, "{}");
        assert_eq!(req.session_secret_ids, [ID]);
        assert_eq!(req.fallback_vendors, [c::AgentVendor::ClaudeCode as i32]);
        assert!(req.runner_profile_id.is_empty());
        if attach {
            assert_eq!(req.existing_sandbox_id, ID);
            assert!(req.sandbox_spec.is_none());
            assert_eq!(req.workspace_path, "/work")
        } else {
            let sandbox = req.sandbox_spec.unwrap();
            assert_eq!(sandbox.memory_mib, 8192);
            assert_eq!(sandbox.workspace_path, "/work")
        }
    }
    let (value, requests) = drive(
        Kind::CrewSend,
        json!({"sessionId":ID,"text":"hello"}),
        vec![
            get(),
            events(0, "old"),
            unary(
                "/SendMessage",
                c::SendMessageResponse {
                    session: crew_session(),
                    input_id: ID.into(),
                },
            ),
            get(),
            events(3, "new"),
        ],
    )
    .await;
    assert_eq!(value, json!({"sessionId":ID,"text":"new"}));
    assert_eq!(
        c::ListSessionEventsRequest::decode(&requests[4][..])
            .unwrap()
            .after_sequence,
        3
    );
}

// The fixture is joined on a test thread. A second runtime thread must close a
// rejected connection, or the fixture blocks while it writes the large body.
#[tokio::test(flavor = "multi_thread")]
async fn only_transcript_pages_may_exceed_the_response_limit() {
    let spec = || json!({"crew":true,"vendor":"openai_codex","prompt":"hello"});
    let session = || {
        vec![
            unary(
                "/CreateSession",
                c::CreateSessionResponse {
                    session: crew_session(),
                },
            ),
            unary(
                "/GetSession",
                c::GetSessionResponse {
                    session: crew_session(),
                },
            ),
        ]
    };

    let mut replies = session();
    replies.push(events_with_tools(0, "answer", 3));
    assert!(replies[2].body.len() > 9 << 20);
    let (value, _) = drive(Kind::Agent, spec(), replies).await;
    assert_eq!(value["text"], "answer");

    // A page above the limit is final, so the fixture serves it only once.
    let mut replies = session();
    replies.push(events_with_tools(0, "answer", 6));
    assert!(replies[2].body.len() > 16 << 20);
    let (step, requests) = drive_step(Kind::Agent, spec(), replies, Status::Paused).await;
    assert_eq!(step.latest().error, "Invalid execution service response.");
    assert_eq!(requests.len(), 3);

    let mut large = crew_session().unwrap();
    large.label = "x".repeat(9 << 20);
    let reply = unary(
        "/CreateSession",
        c::CreateSessionResponse {
            session: Some(large),
        },
    );
    let (step, _) = drive_step(Kind::Agent, spec(), vec![reply], Status::Paused).await;
    assert_eq!(step.latest().error, "Invalid execution service response.");
}

#[tokio::test]
async fn write_finishes_at_utf8_byte_length() {
    let (result, requests) = drive(
        Kind::SandboxWriteFile,
        json!({"sandboxId":ID,"path":"/test","content":"é","mode":420}),
        vec![
            grant(),
            unary("/WriteFile", o::WriteFileResponse::default()),
        ],
    )
    .await;
    assert_eq!(result, json!({"bytesWritten":2}));
    let write = o::WriteFileRequest::decode(&requests[1][..]).unwrap();
    assert_eq!(write.finish.unwrap().mode, 0o644);
    assert_eq!(write.data, "é".as_bytes());
    assert_eq!(write.binding_salt.len(), 32);
}
