// SPDX-License-Identifier: FSL-1.1-ALv2

use std::{
    io::{self, BufRead, BufReader, Read, Write},
    net::TcpListener,
    sync::{Arc, Mutex as StdMutex},
    thread,
};

use super::*;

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
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let token_url = format!(
        "http://{}/fixture-token-endpoint",
        listener.local_addr().unwrap()
    )
    .parse()
    .unwrap();
    let server = thread::spawn(move || {
        let (stream, _) = listener.accept().unwrap();
        let mut request = BufReader::new(stream);
        let mut content_length = 0;
        loop {
            let mut line = String::new();
            assert_ne!(request.read_line(&mut line).unwrap(), 0);
            if line == "\r\n" {
                break;
            }
            if let Some(value) = line.strip_prefix("content-length: ") {
                content_length = value.trim().parse().unwrap();
            }
        }
        request.read_exact(&mut vec![0; content_length]).unwrap();
        write!(
            request.get_mut(),
            "HTTP/1.1 {status}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        )
        .unwrap();
    });
    let service = Service {
        http: Client::builder().no_proxy().build().unwrap(),
        base: String::new(),
        resource: "https://fixture-resource.example",
        scope: "fixture:scope",
        token_url,
        id: FIXTURE_ID.into(),
        secret: FIXTURE_SECRET.into(),
        cache: Mutex::new(None),
    };
    (service, server)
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
        assert_eq!(service.token().await, Err(error));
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
    assert_eq!(service.token().await.as_deref(), Ok(FIXTURE_TOKEN));
    server.join().unwrap();
    assert_eq!(service.token().await.as_deref(), Ok(FIXTURE_TOKEN));
    assert!(logs.lock().unwrap().is_empty());
}
