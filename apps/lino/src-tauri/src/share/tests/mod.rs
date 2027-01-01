// SPDX-License-Identifier: Apache-2.0
use std::{fs, time::SystemTime};

use serde_json::json;
use uuid::Uuid;

use super::{TTL, next, next_at};

#[test]
fn shares_are_atomic_expiring_and_bound_to_the_confirmed_owner() {
    let inbox = tempfile::tempdir().unwrap();
    let root = inbox.path();
    let id = Uuid::now_v7();
    let staging = root.join(format!(".{id}"));
    fs::create_dir(&staging).unwrap();
    fs::write(staging.join("items.json"), br#"{"items":[{"text":{"value":"note"}},{"link":{"value":"https://example.org"}},{"file":{"name":"a.png","mime":"image/png"}}]}"#).unwrap();
    fs::write(staging.join("2"), b"png").unwrap();
    assert!(next(root, "one").unwrap().is_none());
    let path = root.join(id.to_string());
    fs::rename(staging, &path).unwrap();
    let mut draft = next(root, "one").unwrap().unwrap();
    assert_eq!(
        draft.preview(),
        json!({"id":id,"items":["note","https://example.org","a.png"]})
    );
    let modified = fs::metadata(path.join("items.json"))
        .unwrap()
        .modified()
        .unwrap();
    let requests = draft.confirm("one".into()).unwrap();
    assert_eq!(
        fs::metadata(path.join("items.json"))
            .unwrap()
            .modified()
            .unwrap(),
        modified
    );
    assert_eq!(draft.message(0, requests[0]).unwrap()["text"], "note");
    assert_eq!(
        draft.message(1, requests[1]).unwrap()["url"],
        "https://example.org"
    );
    assert_eq!(draft.message(2, requests[2]).unwrap()["content"], "cG5n");
    assert!(next(root, "two").unwrap().is_none());
    assert_eq!(
        next(root, "one")
            .unwrap()
            .unwrap()
            .confirm("one".into())
            .unwrap(),
        requests
    );
    fs::File::options()
        .write(true)
        .open(path.join("items.json"))
        .unwrap()
        .set_modified(SystemTime::now() - TTL)
        .unwrap();
    assert!(next(root, "one").unwrap().is_none());
    assert!(!path.exists());
}

#[test]
fn evicted_files_do_not_block_the_next_share() {
    let inbox = tempfile::tempdir().unwrap();
    let root = inbox.path();
    let empty = root.join(Uuid::now_v7().to_string());
    let partial = root.join(Uuid::now_v7().to_string());
    let ready = root.join(Uuid::now_v7().to_string());
    for path in [&empty, &partial, &ready] {
        fs::create_dir(path).unwrap();
    }
    fs::write(
        partial.join("items.json"),
        br#"{"items":[{"file":{"name":"a.png","mime":"image/png"}}]}"#,
    )
    .unwrap();
    fs::write(
        ready.join("items.json"),
        br#"{"items":[{"text":{"value":"note"}}]}"#,
    )
    .unwrap();
    assert_eq!(next(root, "one").unwrap().unwrap().path, ready);
    assert!(!empty.exists());
    assert!(!partial.exists());
}

#[test]
fn abandoned_staging_batches_expire() {
    let inbox = tempfile::tempdir().unwrap();
    let root = inbox.path();
    let staging = root.join(format!(".{}", Uuid::now_v7()));
    fs::create_dir(&staging).unwrap();
    fs::write(staging.join("2"), b"png").unwrap();
    assert!(
        next_at(root, "one", SystemTime::now() + TTL)
            .unwrap()
            .is_none()
    );
    assert!(!staging.exists());
}

#[test]
fn fresh_and_unrelated_staging_entries_stay() {
    let inbox = tempfile::tempdir().unwrap();
    let root = inbox.path();
    let fresh = root.join(format!(".{}", Uuid::now_v7()));
    let other = root.join(".other");
    for path in [&fresh, &other] {
        fs::create_dir(path).unwrap();
        fs::write(path.join("2"), b"png").unwrap();
    }
    assert!(next_at(root, "one", SystemTime::now()).unwrap().is_none());
    assert!(fresh.join("2").is_file());
    assert!(other.join("2").is_file());
}

#[test]
fn expired_staging_does_not_block_a_ready_draft() {
    let inbox = tempfile::tempdir().unwrap();
    let root = inbox.path();
    let ready = root.join(Uuid::now_v7().to_string());
    fs::create_dir(&ready).unwrap();
    fs::write(
        ready.join("items.json"),
        br#"{"items":[{"text":{"value":"note"}}]}"#,
    )
    .unwrap();
    let staging = root.join(format!(".{}", Uuid::now_v7()));
    fs::create_dir(&staging).unwrap();
    fs::write(staging.join("2"), b"png").unwrap();
    let now = SystemTime::now() + TTL;
    fs::File::options()
        .write(true)
        .open(ready.join("items.json"))
        .unwrap()
        .set_modified(now)
        .unwrap();
    assert_eq!(next_at(root, "one", now).unwrap().unwrap().path, ready);
    assert!(!staging.exists());
}
