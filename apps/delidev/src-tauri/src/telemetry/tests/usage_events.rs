// SPDX-License-Identifier: Apache-2.0

use super::*;

#[test]
fn sends_each_usage_event_at_most_once_per_process() {
    let directory = temporary();
    let fixture = Fixture::new(vec![ok(json!({})), ok(json!({}))]);
    let telemetry = telemetry(&directory, Some(&fixture));
    telemetry.update(BOTH).unwrap();

    run(telemetry.record(UsageEvent::AppStarted));
    run(telemetry.record(UsageEvent::AppStarted));

    assert_eq!(fixture.received().len(), 1);
    fs::remove_dir_all(directory).unwrap();
}

#[test]
fn an_event_skipped_without_analytics_consent_can_be_sent_after_consent() {
    let directory = temporary();
    let fixture = Fixture::new(vec![ok(json!({}))]);
    let telemetry = telemetry(&directory, Some(&fixture));

    run(telemetry.record(UsageEvent::AppStarted));
    assert!(fixture.received().is_empty());

    telemetry.update(BOTH).unwrap();
    run(telemetry.record(UsageEvent::AppStarted));
    assert_eq!(fixture.received().len(), 1);
    fs::remove_dir_all(directory).unwrap();
}

#[test]
fn each_process_can_send_the_same_usage_event_once() {
    let directory = temporary();
    let fixture = Fixture::new(vec![ok(json!({})), ok(json!({}))]);
    let first = telemetry(&directory, Some(&fixture));
    let second = telemetry(&directory, Some(&fixture));
    first.update(BOTH).unwrap();

    run(first.record(UsageEvent::AppStarted));
    run(first.record(UsageEvent::AppStarted));
    run(second.record(UsageEvent::AppStarted));
    run(second.record(UsageEvent::AppStarted));

    assert_eq!(fixture.received().len(), 2);
    fs::remove_dir_all(directory).unwrap();
}
