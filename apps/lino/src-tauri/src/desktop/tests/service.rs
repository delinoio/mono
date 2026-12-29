// SPDX-License-Identifier: Apache-2.0
use std::{cell::RefCell, collections::VecDeque, future, io, path::PathBuf};

use serde_json::{Value, json};
use tokio::{
    io::{AsyncBufReadExt, AsyncWriteExt, BufReader, DuplexStream},
    sync::oneshot,
};

use super::{Action, Management, Result, manage, remove_agent, status};

const UNENROLLED: &str = r#"{"version":"0.3.4","supported":true}"#;
const ENROLLED: &str =
    r#"{"version":"0.3.4","supported":true,"organization_id":"one","device_id":"d"}"#;
const TOKEN: &str = "synthetic-enrollment-token";

struct Exchange {
    request: Value,
    response: Option<&'static str>,
    pause: Option<(oneshot::Sender<()>, oneshot::Receiver<()>)>,
}

#[derive(Default)]
struct Fixture {
    exchanges: VecDeque<Exchange>,
    credential: Option<Vec<u8>>,
    read_fails: bool,
    delete_fails: bool,
    still_installed: bool,
    unexpected_request: bool,
    lock_dir: Option<tempfile::TempDir>,
}

thread_local! {
    static FIXTURE: RefCell<Fixture> = RefCell::default();
}

fn expect(request: Value, response: Option<&'static str>) {
    FIXTURE.with_borrow_mut(|f| {
        f.exchanges.push_back(Exchange {
            request,
            response,
            pause: None,
        });
    });
}

fn expect_status(response: &'static str) {
    expect(json!({"action": "status"}), Some(response));
}

fn stored() -> Option<Vec<u8>> {
    FIXTURE.with_borrow(|f| f.credential.clone())
}

fn test(body: impl Future<Output = ()>) {
    FIXTURE.set(Fixture {
        lock_dir: Some(tempfile::tempdir().unwrap()),
        ..Default::default()
    });
    tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .start_paused(true)
        .build()
        .unwrap()
        .block_on(body);
    FIXTURE.with_borrow(|f| {
        assert!(f.exchanges.is_empty());
        assert!(!f.unexpected_request);
    });
    FIXTURE.set(Fixture::default());
}

pub(super) fn enrollment_lock_dir() -> Option<PathBuf> {
    FIXTURE.with_borrow(|f| f.lock_dir.as_ref().map(|dir| dir.path().to_owned()))
}

pub(super) mod platform {
    use super::*;

    pub fn pending() -> Result<Option<Vec<u8>>> {
        if FIXTURE.with_borrow(|f| f.read_fails) {
            return Err("permission_denied");
        }
        Ok(stored())
    }

    pub fn save(data: &[u8]) -> Result<()> {
        FIXTURE.with_borrow_mut(|f| f.credential = Some(data.to_vec()));
        Ok(())
    }

    pub fn forget() -> Result<()> {
        FIXTURE.with_borrow_mut(|f| {
            if f.delete_fails {
                return Err("permission_denied");
            }
            f.credential = None;
            Ok(())
        })
    }

    pub fn installed() -> bool {
        FIXTURE.with_borrow(|f| f.still_installed)
    }

    pub fn platform() -> Option<&'static str> {
        Some("test")
    }

    pub async fn connect() -> io::Result<DuplexStream> {
        let exchange = FIXTURE.with_borrow_mut(|f| f.exchanges.pop_front().unwrap());
        let (client, server) = tokio::io::duplex(4096);
        tokio::spawn(async move {
            let mut server = BufReader::new(server);
            let mut line = String::new();
            server.read_line(&mut line).await.unwrap();
            let request: Value = serde_json::from_str(&line).unwrap();
            FIXTURE.with_borrow_mut(|f| f.unexpected_request |= request != exchange.request);
            if let Some((started, release)) = exchange.pause {
                started.send(()).unwrap();
                release.await.unwrap();
            }
            if let Some(response) = exchange.response {
                let server = server.get_mut();
                server.write_all(response.as_bytes()).await.unwrap();
                server.write_all(b"\n").await.unwrap();
            } else {
                future::pending::<()>().await;
            }
        });
        Ok(client)
    }
}

pub(super) mod installer {
    use super::Result;

    pub fn compatible(version: &str) -> bool {
        version == "0.3.4"
    }

    pub async fn run(remove: bool) -> Result<()> {
        assert!(remove);
        Ok(())
    }
}

async fn time_out_enrollment(state: &Management) -> Vec<u8> {
    expect_status(UNENROLLED);
    expect(
        json!({"action": "enroll", "organization_id": "one", "token": TOKEN}),
        None,
    );
    assert!(matches!(
        manage(state, Action::Enroll, "one", Some(TOKEN.into()), None).await,
        Err("unavailable")
    ));
    stored().unwrap()
}

#[test]
fn status_clears_the_token_after_a_lost_reply_and_repair_starts_without_it() {
    test(async {
        let state = Management::default();
        time_out_enrollment(&state).await;

        expect_status(ENROLLED);
        expect_status(ENROLLED);
        let enrolled = manage(&state, Action::Status, "", None, None)
            .await
            .unwrap();
        assert_eq!(enrolled.device_id, "d");
        assert!(stored().is_none());

        expect_status(UNENROLLED);
        let repaired = manage(&state, Action::Status, "", None, None)
            .await
            .unwrap();
        assert!(repaired.pending_organization_id.is_empty());
    });
}

#[test]
fn tray_status_clears_the_token_after_a_lost_reply() {
    test(async {
        time_out_enrollment(&Management::default()).await;

        expect_status(ENROLLED);
        expect_status(ENROLLED);
        let enrolled = status().await.unwrap();
        assert_eq!(enrolled.device_id, "d");
        assert!(stored().is_none());
    });
}

#[test]
fn tray_status_stays_available_while_another_instance_holds_the_lock() {
    test(async {
        let credential = time_out_enrollment(&Management::default()).await;
        let other_instance = super::enrollment_lock().unwrap();

        expect_status(ENROLLED);
        assert_eq!(status().await.unwrap().device_id, "d");
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));

        drop(other_instance);
        expect_status(ENROLLED);
        expect_status(ENROLLED);
        assert_eq!(status().await.unwrap().device_id, "d");
        assert!(stored().is_none());
    });
}

#[test]
fn unfinished_enrollment_keeps_the_same_token_for_retry() {
    test(async {
        let state = Management::default();
        let credential = time_out_enrollment(&state).await;

        expect_status(UNENROLLED);
        let pending = manage(&state, Action::Status, "", None, None)
            .await
            .unwrap();
        assert_eq!(pending.pending_organization_id, "one");
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));

        expect_status(UNENROLLED);
        expect(
            json!({"action": "enroll", "organization_id": "one", "token": TOKEN}),
            Some(ENROLLED),
        );
        assert!(
            manage(&state, Action::Enroll, "one", None, None)
                .await
                .is_ok()
        );
        assert!(stored().is_none());
    });
}

#[test]
fn enroll_clears_a_completed_token_before_reporting_an_organization_conflict() {
    test(async {
        let state = Management::default();
        time_out_enrollment(&state).await;

        expect_status(ENROLLED);
        assert!(matches!(
            manage(&state, Action::Enroll, "two", None, None).await,
            Err("organization_conflict")
        ));
        assert!(stored().is_none());
    });
}

#[test]
fn credential_read_failure_preserves_the_service_status() {
    test(async {
        let state = Management::default();
        let credential = time_out_enrollment(&state).await;
        FIXTURE.with_borrow_mut(|f| f.read_fails = true);

        expect_status(UNENROLLED);
        let status = manage(&state, Action::Status, "", None, None)
            .await
            .unwrap();
        assert!(status.installed);
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));
    });
}

#[test]
fn credential_delete_failure_preserves_status_and_cleanup_retries() {
    test(async {
        let state = Management::default();
        let credential = time_out_enrollment(&state).await;
        FIXTURE.with_borrow_mut(|f| f.delete_fails = true);

        expect_status(ENROLLED);
        expect_status(ENROLLED);
        let enrolled = manage(&state, Action::Status, "", None, None)
            .await
            .unwrap();
        assert_eq!(enrolled.device_id, "d");
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));

        FIXTURE.with_borrow_mut(|f| f.delete_fails = false);
        expect_status(ENROLLED);
        expect_status(ENROLLED);
        assert!(manage(&state, Action::Status, "", None, None).await.is_ok());
        assert!(stored().is_none());
    });
}

#[test]
fn confirmed_removal_clears_the_token_and_canceled_removal_keeps_it() {
    test(async {
        let credential = time_out_enrollment(&Management::default()).await;
        FIXTURE.with_borrow_mut(|f| f.still_installed = true);
        assert_eq!(remove_agent().await, Err("install_canceled"));
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));

        FIXTURE.with_borrow_mut(|f| f.still_installed = false);
        assert_eq!(remove_agent().await, Ok(()));
        assert!(stored().is_none());
    });
}

#[test]
fn temporary_delete_failure_after_removal_does_not_leave_a_pending_organization() {
    test(async {
        time_out_enrollment(&Management::default()).await;
        FIXTURE.with_borrow_mut(|f| f.delete_fails = true);
        assert_eq!(remove_agent().await, Ok(()));
        assert_eq!(stored().as_deref(), Some(b"null".as_slice()));

        FIXTURE.with_borrow_mut(|f| f.delete_fails = false);
        expect_status(UNENROLLED);
        let repaired = manage(&Management::default(), Action::Status, "", None, None)
            .await
            .unwrap();
        assert!(repaired.pending_organization_id.is_empty());
    });
}

#[test]
fn delayed_status_from_another_instance_preserves_the_new_token() {
    test(async {
        let (status_started, status_received) = oneshot::channel();
        let (release_status, hold_status) = oneshot::channel();
        expect_status(ENROLLED);
        FIXTURE.with_borrow_mut(|f| {
            f.exchanges.back_mut().unwrap().pause = Some((status_started, hold_status));
        });
        let old_status = tokio::spawn(async move {
            manage(&Management::default(), Action::Status, "", None, None).await
        });
        status_received.await.unwrap();

        expect_status(UNENROLLED);
        expect(
            json!({"action": "enroll", "organization_id": "two", "token": TOKEN}),
            Some(r#"{"error":"enrollment_failed"}"#),
        );
        assert!(matches!(
            manage(
                &Management::default(),
                Action::Enroll,
                "two",
                Some(TOKEN.into()),
                None
            )
            .await,
            Err("enrollment_failed")
        ));
        let credential = stored().unwrap();

        expect_status(UNENROLLED);
        release_status.send(()).unwrap();
        assert_eq!(old_status.await.unwrap().unwrap().device_id, "d");
        assert_eq!(stored().as_deref(), Some(credential.as_slice()));
    });
}
