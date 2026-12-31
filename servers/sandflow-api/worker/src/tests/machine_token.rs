// SPDX-License-Identifier: FSL-1.1-ALv2

use std::{
    io::{self, BufRead, BufReader, Read, Write},
    net::{TcpListener, TcpStream},
    sync::{Arc, Mutex as StdMutex, mpsc},
    thread,
};

use base64::{Engine, engine::general_purpose::STANDARD};
use sandflow_worker::{Definition, Execution, Kind, Mode, Run, encode};

use super::*;
use crate::sand::{DevSession, DeviceState, GetDevSessionResponse, GuestOs, RequestState};

const FIXTURE_ID: &str = "fixture-client-id";
const FIXTURE_SECRET: &str = "fixture-client-secret";
const FIXTURE_TOKEN: &str = "fixture-access-token";

struct LogWriter(Arc<StdMutex<Vec<u8>>>);

impl Write for LogWriter {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        self.0.lock().unwrap().write(bytes)
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn token_fixture(status: &'static str, body: &'static str) -> (Service, thread::JoinHandle<()>) {
    token_fixture_with(move |mut stream| {
        write!(
            stream,
            "HTTP/1.1 {status}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        )
        .unwrap();
    })
}

fn token_fixture_with(
    respond: impl FnOnce(TcpStream) + Send + 'static,
) -> (Service, thread::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let service = fixture_service(&listener);
    let server = thread::spawn(move || {
        let (path, stream) = accept_fixture_request(&listener);
        assert_eq!(path, "/fixture-token-endpoint");
        respond(stream);
    });
    (service, server)
}

fn fixture_service(listener: &TcpListener) -> Service {
    let base = format!("http://{}/", listener.local_addr().unwrap());
    let token_url = format!("{base}fixture-token-endpoint").parse().unwrap();
    Service {
        http: Client::builder().no_proxy().build().unwrap(),
        base,
        resource: "https://fixture-resource.example",
        scope: "fixture:scope",
        token_url,
        id: FIXTURE_ID.into(),
        secret: FIXTURE_SECRET.into(),
        cache: Mutex::new(None).into(),
        grant: None,
    }
}

fn accept_fixture_request(listener: &TcpListener) -> (String, TcpStream) {
    let (stream, _) = listener.accept().unwrap();
    let (path, _, stream) = read_fixture_request(stream);
    (path, stream)
}

fn read_fixture_request(stream: TcpStream) -> (String, Option<String>, TcpStream) {
    let mut request = BufReader::new(stream);
    let mut request_line = String::new();
    request.read_line(&mut request_line).unwrap();
    let path = request_line.split_whitespace().nth(1).unwrap().into();
    let mut content_length = 0;
    let mut authorization = None;
    loop {
        let mut line = String::new();
        assert_ne!(request.read_line(&mut line).unwrap(), 0);
        if line == "\r\n" {
            break;
        }
        if let Some((name, value)) = line.split_once(':') {
            if name.eq_ignore_ascii_case("content-length") {
                content_length = value.trim().parse().unwrap();
            } else if name.eq_ignore_ascii_case("authorization") {
                authorization = Some(value.trim().to_owned());
            }
        }
    }
    request.read_exact(&mut vec![0; content_length]).unwrap();
    (path, authorization, request.into_inner())
}

fn fixture_response(mut stream: TcpStream, content_type: &str, body: &[u8]) {
    write!(
        stream,
        "HTTP/1.1 200 OK\r\nContent-Type: {content_type}\r\nContent-Length: {}\r\nConnection: \
         close\r\n\r\n",
        body.len()
    )
    .unwrap();
    stream.write_all(body).unwrap();
}

#[tokio::test]
async fn configured_machine_identity() {
    use ExpectedToken::{Granted, Missing, Rejected};

    enum ExpectedToken {
        Granted(&'static str),
        Missing,
        Rejected,
    }

    let _ = rustls::crypto::ring::default_provider().install_default();
    let http = Client::builder().no_proxy().build().unwrap();
    let logs = Arc::new(StdMutex::new(Vec::new()));
    let captured = logs.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .with_writer(move || LogWriter(captured.clone()))
        .finish();
    let _guard = tracing::subscriber::set_default(subscriber);

    let padded = format!("\x0b {FIXTURE_SECRET}\t\n\r\x0c");
    let unicode_edges = "\u{00a0}fixture-client-secret\u{00a0}";
    let padded_unicode_edges = format!(" \t{unicode_edges}\n");
    for (name, secret, outcome) in [
        ("padded", Some(padded.as_str()), Granted(FIXTURE_SECRET)),
        ("ASCII whitespace only", Some(" \t\n\x0b\x0c\r"), Missing),
        ("empty", Some(""), Missing),
        ("unset", None, Missing),
        (
            "interior space",
            Some("fixture secret"),
            Granted("fixture secret"),
        ),
        ("clean", Some(FIXTURE_SECRET), Granted(FIXTURE_SECRET)),
        (
            "non-ASCII whitespace at edges",
            Some(padded_unicode_edges.as_str()),
            Granted(unicode_edges),
        ),
        (
            "non-ASCII whitespace only",
            Some("\u{00a0}"),
            Granted("\u{00a0}"),
        ),
        ("padded rejected", Some(padded.as_str()), Rejected),
    ] {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let endpoint = format!(
            " http://{}/fixture-token-endpoint\t",
            listener.local_addr().unwrap()
        );
        let id = format!(" {FIXTURE_ID} ");
        let clients = Clients::from_env(http.clone(), |key| {
            match key {
                "ACCOUNTS_API_URL" => Some("https://accounts.example"),
                "LOGTO_TOKEN_ENDPOINT" => Some(endpoint.as_str()),
                "LOGTO_M2M_CLIENT_ID" => Some(id.as_str()),
                "LOGTO_M2M_CLIENT_SECRET" => secret,
                _ => None,
            }
            .map(str::to_owned)
        });
        let expected = match outcome {
            Granted(secret) => secret,
            Rejected => FIXTURE_SECRET,
            Missing => {
                assert!(
                    matches!(clients, Err(error) if error.to_string() == "missing LOGTO_M2M_CLIENT_SECRET"),
                    "{name}: expected missing identity"
                );
                let listener = listener.into_std().unwrap();
                assert!(
                    matches!(listener.accept(), Err(error) if error.kind() == io::ErrorKind::WouldBlock)
                );
                assert!(logs.lock().unwrap().is_empty());
                continue;
            }
        };
        let clients =
            clients.unwrap_or_else(|_| panic!("{name}: fixture client construction failed"));
        let deadline = Instant::now() + Duration::from_secs(10);
        let grant_token = matches!(outcome, Granted(_));
        let respond = async {
            let (stream, _) = timeout_at(deadline, listener.accept())
                .await
                .unwrap_or_else(|_| panic!("{name}: fixture request timed out"))
                .unwrap();
            tokio::task::spawn_blocking(move || {
                let stream = stream.into_std().unwrap();
                stream.set_nonblocking(false).unwrap();
                stream.set_read_timeout(Some(Duration::from_secs(5))).unwrap();
                stream.set_write_timeout(Some(Duration::from_secs(5))).unwrap();
                let (path, authorization, mut stream) = read_fixture_request(stream);
                assert_eq!(path, "/fixture-token-endpoint");
                let header = format!(
                    "Basic {}",
                    STANDARD.encode(format!("{FIXTURE_ID}:{expected}"))
                );
                assert!(authorization.as_deref() == Some(header.as_str()), "{name}: unexpected Basic credential");
                if grant_token {
                    fixture_response(
                        stream,
                        "application/json",
                        br#"{"access_token":"fixture-access-token","token_type":"Bearer","expires_in":120}"#,
                    );
                } else {
                    stream.write_all(b"HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\nConnection: close\r\n\r\n").unwrap();
                }
            })
            .await
            .unwrap();
        };
        let (token, ()) = tokio::join!(clients.crew.token(deadline), respond);
        let event = std::mem::take(&mut *logs.lock().unwrap());
        if matches!(outcome, Rejected) {
            assert!(
                matches!(token, Err(Error::Rejected)),
                "{name}: expected token rejection"
            );
            let output = std::str::from_utf8(&event).unwrap();
            assert!(output.contains("logto_machine_token_failed"));
            assert!(
                !output.contains(expected),
                "{name}: fixture credential in log"
            );
        } else {
            assert!(
                matches!(token, Ok(token) if token == FIXTURE_TOKEN),
                "{name}: expected a fixture token"
            );
            assert!(event.is_empty());
        }
    }
}

#[tokio::test]
async fn expired_stream_waiters_do_not_start_or_log_a_token_fetch() {
    let _ = rustls::crypto::ring::default_provider().install_default();
    let logs = Arc::new(StdMutex::new(Vec::new()));
    let captured = logs.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .with_writer(move || LogWriter(captured.clone()))
        .finish();
    let _guard = tracing::subscriber::set_default(subscriber);
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    listener.set_nonblocking(true).unwrap();
    let service = fixture_service(&listener);
    let cache = service.cache.lock().await;
    let deadline = Instant::now() + Duration::from_millis(200);
    let exec = || {
        timeout_at(
            deadline,
            service.stream(
                deadline,
                "fixture-owner",
                "ExecDevSession",
                crate::sand::ExecDevSessionRequest::default(),
            ),
        )
    };
    let mut first = Box::pin(exec());
    let mut second = Box::pin(exec());
    let mut unary = Box::pin(service.before::<GetDevSessionResponse>(
        deadline,
        "fixture-owner",
        "GetDevSession",
        crate::sand::GetDevSessionRequest::default(),
    ));
    assert!(futures_util::poll!(first.as_mut()).is_pending());
    assert!(futures_util::poll!(second.as_mut()).is_pending());
    assert!(futures_util::poll!(unary.as_mut()).is_pending());

    // Keep the calls unpolled until their timers and cache access are ready
    // together. Tokio polls each call before its timer.
    tokio::time::sleep_until(deadline).await;
    drop(cache);
    assert!(matches!(first.await, Ok(Err(Error::DeadlineExpired))));
    assert!(matches!(second.await, Ok(Err(Error::DeadlineExpired))));
    assert_eq!(unary.await, Err(Error::Timeout));
    tokio::task::yield_now().await;
    let bytes = logs.lock().unwrap();
    assert!(
        bytes.is_empty(),
        "unexpected warning after the cache wait: {}",
        String::from_utf8_lossy(&bytes)
    );
    assert_eq!(
        listener.accept().unwrap_err().kind(),
        io::ErrorKind::WouldBlock
    );
}

#[tokio::test]
async fn sandbox_poll_deadline_logs_one_in_flight_token_timeout() {
    check_sandbox_poll_timeout(true).await;
}

#[tokio::test]
async fn sandbox_poll_deadline_after_token_fetch_is_silent() {
    check_sandbox_poll_timeout(false).await;
}

async fn check_sandbox_poll_timeout(stall_token: bool) {
    let _ = rustls::crypto::ring::default_provider().install_default();
    let logs = Arc::new(StdMutex::new(Vec::new()));
    let captured = logs.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .with_writer(move || LogWriter(captured.clone()))
        .finish();
    let _guard = tracing::subscriber::set_default(subscriber);
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let service = fixture_service(&listener);
    let (received, request) = mpsc::channel();
    let (release, wait) = mpsc::channel();
    let server = thread::spawn(move || {
        let (path, stream) = accept_fixture_request(&listener);
        assert_eq!(path, "/fixture-token-endpoint");
        // The first grant is valid but has too little lifetime for reuse
        // when this fixture needs to stall the second token POST.
        let ttl = if stall_token { 30 } else { 120 };
        fixture_response(
            stream,
            "application/json",
            format!(
                r#"{{"access_token":"{FIXTURE_TOKEN}","token_type":"Bearer","expires_in":{ttl}}}"#
            )
            .as_bytes(),
        );
        let (path, stream) = accept_fixture_request(&listener);
        assert_eq!(path, "/GetDevSession");
        let response = GetDevSessionResponse {
            dev_session: Some(DevSession {
                dev_session_id: "fixture-session".into(),
                organization_id: "fixture-org".into(),
                runner_profile_id: "fixture-profile".into(),
                owner_user_id: "fixture-owner".into(),
                guest_os: GuestOs::Linux.into(),
                state: RequestState::Running.into(),
                device_state: DeviceState::Online.into(),
                ..Default::default()
            }),
        };
        fixture_response(stream, "application/proto", &response.encode_to_vec());
        let (path, _stream) = accept_fixture_request(&listener);
        received.send(path).unwrap();
        let _ = wait.recv_timeout(Duration::from_secs(12));
    });

    let now = chrono::Utc::now();
    let mut execution = Execution {
        run: Run::new(
            "fixture-workflow".into(),
            Definition {
                mode: Mode::Goal,
                source: String::new(),
                constraints: String::new(),
                allow_delegation: false,
            },
            String::new(),
            now,
        ),
        organization_id: "fixture-org".into(),
        runner_profile_id: "fixture-profile".into(),
        vendor: 0,
        memory_revision: 0,
    };
    let step = &mut execution.run.steps[0];
    step.kind = Kind::Command;
    step.payload = Some(encode(serde_json::json!({"command": ["fixture-command"]})));
    step.attempts[0].session_id = "fixture-session".into();
    step.attempts[0].state = Some(encode(serde_json::json!({
        "ExecID": "fixture-exec",
        "Attach": !stall_token,
        "Interruptions": 0,
        "Finished": false,
        "Error": ""
    })));
    let begin = Instant::now();
    let result = tokio::time::timeout(
        Duration::from_secs(7),
        crate::sandbox::execute(
            &service,
            "fixture-owner",
            &execution,
            &execution.run.steps[0],
            begin + Duration::from_secs(15),
        ),
    )
    .await;
    let _ = release.send(());
    let response = result
        .expect("the 5-second poll must end")
        .ok()
        .expect("pending response");
    server.join().unwrap();
    assert!(begin.elapsed() >= Duration::from_secs(5));
    assert!(response.pending && response.error.is_empty());
    let state: serde_json::Value = serde_json::from_str(response.state.unwrap().get()).unwrap();
    assert_eq!(state["ExecID"], "fixture-exec");
    assert_eq!(state["Attach"], true);
    assert_eq!(
        request.try_recv().unwrap(),
        if stall_token {
            "/fixture-token-endpoint"
        } else {
            "/AttachDevSessionExec"
        }
    );
    let bytes = std::mem::take(&mut *logs.lock().unwrap());
    if !stall_token {
        assert!(bytes.is_empty());
        return;
    }
    let output = std::str::from_utf8(&bytes).unwrap();
    for forbidden in [
        service.token_url.as_str(),
        FIXTURE_ID,
        FIXTURE_SECRET,
        FIXTURE_TOKEN,
    ] {
        assert!(
            !output.contains(forbidden),
            "sensitive fixture data in {output}"
        );
    }
    let event: serde_json::Value = serde_json::from_slice(&bytes).expect("one JSON record");
    assert_eq!(event["level"], "WARN");
    let fields = &event["fields"];
    assert_eq!(fields["message"], "logto_machine_token_failed");
    assert_eq!(fields["resource"], service.resource);
    assert_eq!(fields["scope"], service.scope);
    assert_eq!(fields["kind"], "timeout");
    assert!(fields.get("status").is_none());
}

#[tokio::test]
async fn accounts_deadline_logs_one_in_flight_token_timeout() {
    check_accounts_token_timeout(false).await;
}

#[tokio::test]
async fn worker_turn_deadline_logs_one_in_flight_accounts_token_timeout() {
    check_accounts_token_timeout(true).await;
}

async fn check_accounts_token_timeout(turn_expires_first: bool) {
    let _ = rustls::crypto::ring::default_provider().install_default();
    let logs = Arc::new(StdMutex::new(Vec::new()));
    let captured = logs.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .with_writer(move || LogWriter(captured.clone()))
        .finish();
    let _guard = tracing::subscriber::set_default(subscriber);

    let (received, request) = mpsc::channel();
    let (release, wait) = mpsc::channel();
    let (directory, server) = token_fixture_with(move |_stream| {
        received.send(()).unwrap();
        wait.recv_timeout(Duration::from_secs(12)).unwrap();
    });
    let token_url = directory.token_url.clone();
    let unused_service = || Service {
        http: directory.http.clone(),
        base: String::new(),
        resource: directory.resource,
        scope: directory.scope,
        token_url: token_url.clone(),
        id: FIXTURE_ID.into(),
        secret: FIXTURE_SECRET.into(),
        cache: Mutex::new(None).into(),
        grant: None,
    };
    let clients = Clients {
        crew: unused_service(),
        run: unused_service(),
        own: unused_service(),
        billing: unused_service(),
        directory,
    };
    let turn_deadline =
        Instant::now() + Duration::from_millis(if turn_expires_first { 800 } else { 9500 });
    let result = timeout_at(
        turn_deadline,
        clients.authorize(
            "fixture-user",
            "fixture-org",
            uuid::Uuid::nil(),
            turn_deadline,
        ),
    )
    .await;
    release.send(()).unwrap();
    server.join().unwrap();
    request.try_recv().expect("fixture received the token POST");
    if turn_expires_first {
        assert!(result.is_err());
    } else {
        assert_eq!(result.unwrap(), Err(FAILED));
    }

    let bytes = std::mem::take(&mut *logs.lock().unwrap());
    let output = std::str::from_utf8(&bytes).unwrap();
    for forbidden in [token_url.as_str(), FIXTURE_ID, FIXTURE_SECRET] {
        assert!(
            !output.contains(forbidden),
            "sensitive fixture data in {output}"
        );
    }
    let event: serde_json::Value = serde_json::from_slice(&bytes).expect("one JSON record");
    assert_eq!(event["level"], "WARN");
    let fields = &event["fields"];
    assert_eq!(fields["message"], "logto_machine_token_failed");
    assert_eq!(fields["resource"], "https://fixture-resource.example");
    assert_eq!(fields["scope"], "fixture:scope");
    assert_eq!(fields["kind"], "timeout");
    assert!(fields.get("status").is_none());

    let directory = &clients.directory;
    let _cache = directory.cache.lock().await;
    let result: RpcResult<accounts::CheckProductAccessResponse> = directory
        .before(
            Instant::now() + Duration::from_millis(20),
            "",
            "CheckProductAccess",
            accounts::CheckProductAccessRequest::default(),
        )
        .await;
    assert_eq!(result, Err(Error::Timeout));
    assert!(logs.lock().unwrap().is_empty());
}

#[tokio::test]
async fn machine_token_logs_only_failed_fetches() {
    let _ = rustls::crypto::ring::default_provider().install_default();
    let logs = Arc::new(StdMutex::new(Vec::new()));
    let captured = logs.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .with_writer(move || LogWriter(captured.clone()))
        .finish();
    let _guard = tracing::subscriber::set_default(subscriber);
    let deadline = Instant::now() + Duration::from_secs(20);

    for (status, body, error, kind, logged_status) in [
        (
            "401 Unauthorized",
            r#"{"error":"invalid_client","error_description":"fixture-client-secret"}"#,
            Error::Rejected,
            "status",
            Some(401),
        ),
        ("200 OK", FIXTURE_TOKEN, Error::Invalid, "decode", None),
        (
            "200 OK",
            r#"{"access_token":"fixture-access-token","token_type":"Bearer","expires_in":0}"#,
            Error::Invalid,
            "invalid_grant",
            None,
        ),
    ] {
        let (service, server) = token_fixture(status, body);
        assert_eq!(service.token(deadline).await, Err(error));
        server.join().unwrap();
        let bytes = std::mem::take(&mut *logs.lock().unwrap());
        let output = std::str::from_utf8(&bytes).unwrap();
        for forbidden in [
            service.token_url.as_str(),
            FIXTURE_ID,
            FIXTURE_SECRET,
            FIXTURE_TOKEN,
            "invalid_client",
        ] {
            assert!(
                !output.contains(forbidden),
                "sensitive fixture data in {output}"
            );
        }
        let event: serde_json::Value = serde_json::from_slice(&bytes).expect("one JSON record");
        assert_eq!(event["level"], "WARN");
        let fields = &event["fields"];
        assert_eq!(fields["message"], "logto_machine_token_failed");
        assert_eq!(fields["kind"], kind);
        assert_eq!(fields["resource"], service.resource);
        assert_eq!(fields["scope"], service.scope);
        assert_eq!(
            fields.get("status").and_then(serde_json::Value::as_u64),
            logged_status
        );
        assert_eq!(fields.get("status").is_some(), logged_status.is_some());
    }

    let (service, server) = token_fixture(
        "200 OK",
        r#"{"access_token":"fixture-access-token","token_type":"Bearer","expires_in":120}"#,
    );
    assert_eq!(service.token(deadline).await.as_deref(), Ok(FIXTURE_TOKEN));
    server.join().unwrap();
    assert_eq!(service.token(deadline).await.as_deref(), Ok(FIXTURE_TOKEN));
    assert!(logs.lock().unwrap().is_empty());
}

#[test]
fn worker_requires_accounts_origin() {
    for value in ["", "http://invalid.example", "https://example.org/path"] {
        let result = Clients::from_env(Client::new(), |key| {
            Some(
                match key {
                    "LOGTO_TOKEN_ENDPOINT" => "https://issuer.example/token",
                    "ACCOUNTS_API_URL" => value,
                    _ => "fixture",
                }
                .to_owned(),
            )
        });
        assert!(matches!(result, Err(error) if error.to_string()=="invalid ACCOUNTS_API_URL"));
    }
}
