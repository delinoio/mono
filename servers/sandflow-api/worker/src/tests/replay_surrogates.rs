// SPDX-License-Identifier: FSL-1.1-ALv2

use super::*;

#[test]
fn replay_enforces_the_original_json_payload_size() {
    let run = fresh(Mode::Typescript);
    let journal = |payload_size: usize| {
        let padding = "x".repeat(payload_size - r#"{"prompt":"\ud83d"}"#.len());
        format!(
            r#"sandflow:{{"step":{{"ordinal":1,"kind":"agent","name":"Review","payload":{{"prompt":"{padding}\ud83d"}}}}}}"#
        )
    };
    let limit = 256 << 10;
    assert!(replay::decode(&run, journal(limit).as_bytes()).is_some());
    assert!(replay::decode(&run, journal(limit + 1).as_bytes()).is_none());
}

#[test]
fn replay_preserves_surrogate_pairs_and_escaped_backslash_text() {
    let run = fresh(Mode::Typescript);
    let line = r#"sandflow:{"step":{"ordinal":1,"kind":"agent","name":"Review","payload":{"prompt":"\ud83d\uDE00 \\ud83d \ud800\ud83d\ude00"}}}"#;
    let decision = replay::decode(&run, line.as_bytes()).unwrap();
    let decision: serde_json::Value = serde_json::from_str(decision.get()).unwrap();
    assert_eq!(decision["steps"][0]["payload"]["prompt"], r"😀 \ud83d �😀");
}
