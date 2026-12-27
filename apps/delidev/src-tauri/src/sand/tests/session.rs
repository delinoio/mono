// SPDX-License-Identifier: Apache-2.0

use super::*;

#[test]
fn a_temporary_failure_keeps_the_grant_for_the_next_request() {
    let fixture = Fixture::with_url(|_| {
        vec![
            respond(503, &[], "{}"),
            ok(json!({"access_token":"crew","refresh_token":"rotated","expires_in":300})),
            respond(400, &[], r#"{"error":"invalid_grant"}"#),
        ]
    });
    let sand = sand(&fixture);
    tauri::async_runtime::block_on(async {
        let id = Uuid::now_v7();
        sand.session
            .lock()
            .await
            .start(id, "saved".to_owned().into())
            .unwrap();
        assert!(sand.access(id, Product::SandCrew).await.is_err());
        assert_eq!(sand.session.lock().await.status().unwrap(), Some(id));
        assert_eq!(
            sand.access(id, Product::SandCrew).await.unwrap().expose(),
            "crew"
        );
        assert_eq!(
            sand.access(id, Product::SandRun).await.unwrap_err().code,
            ErrorCode::CredentialExpired
        );
        assert_eq!(sand.session.lock().await.status().unwrap(), None);
    });
    let requests = fixture.received();
    assert!(requests[1].body.contains("refresh_token=saved"));
    assert!(requests[2].body.contains("refresh_token=rotated"));
}
