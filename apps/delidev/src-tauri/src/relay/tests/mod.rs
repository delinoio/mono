// SPDX-License-Identifier: Apache-2.0

use std::collections::HashMap;

use serde_json::{Value, json};
use url::Url;

use super::{
    testing::{RelayFixture, TestDevice, eventually, texts},
    *,
};
use crate::{
    http::testing::{Fixture, ok, respond},
    operation::testing::capture_logs,
    services::registration::RegistrationTarget,
    vault::record::Record,
};

fn run<T>(future: impl Future<Output = T>) -> T {
    tauri::async_runtime::block_on(future)
}

fn nowhere() -> Url {
    "http://127.0.0.1:9/".parse().unwrap()
}

fn sentry(relay: &RelayFixture) -> TestDevice {
    TestDevice::new(ServiceId::Sentry, &nowhere(), relay)
}

impl TestDevice {
    fn id(&self) -> Uuid {
        self.test.connection_id
    }

    fn enable(&self, source: EventSource) -> Result<ConnectionNotifications, CommandError> {
        run(self.relay.enable(self.id(), source))
    }

    fn contents(&self) -> Contents {
        self.test.core.connections().vault().read().unwrap()
    }

    fn change(&self, change: impl FnOnce(&mut Contents)) {
        let vault = self.test.core.connections().vault();
        vault
            .update(|contents| {
                change(contents);
                Ok::<_, CommandError>(())
            })
            .unwrap();
    }

    fn records(&self) -> Vec<Record> {
        self.contents().records.into_values().collect()
    }

    fn state(&self) -> NotificationState {
        run(self.relay.list()).unwrap()[0].state
    }

    fn sync(&self) -> Result<bool, CommandError> {
        run(self.relay.sync()).map(|session| session.is_some())
    }

    fn start(&self) {
        tauri::async_runtime::spawn(self.relay.clone().run());
    }

    fn connection(&self) -> RelayConnection {
        run(self.relay.info()).unwrap().connection
    }

    fn check(&self) {
        run(self.relay.check(self.id()));
    }
}

#[test]
fn enabling_registers_the_device_and_stores_the_endpoint() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    // An app without notifications never contacts the relay.
    assert_eq!(device.sync(), Ok(false));
    assert!(relay.calls().is_empty());

    let result = device.enable(EventSource::Webhook).unwrap();

    assert_eq!(result.state, NotificationState::Active);
    assert_eq!(relay.calls(), ["RegisterDevice", "CreateEndpoint"]);
    let json = serde_json::to_string(&result).unwrap();
    assert!(
        !json.contains("secret") && !json.contains("endpoint-"),
        "{json}"
    );
    let contents = device.contents();
    let (_, endpoint) = contents.endpoints()[0];
    assert!(endpoint.endpoint_secret.expose().starts_with("endpoint-"));

    // A repeated call creates nothing.
    device.enable(EventSource::Webhook).unwrap();
    assert_eq!(relay.count("CreateEndpoint"), 1);
    assert_eq!(relay.count("SubscribeEndpoint"), 0);
}

#[test]
fn enabling_checks_the_event_source_and_the_connection() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);

    assert_eq!(
        device.enable(EventSource::CheckRequest),
        Err(CommandError::invalid(Field::EventSource))
    );
    assert_eq!(
        run(device.relay.enable(Uuid::now_v7(), EventSource::Webhook)),
        Err(ErrorCode::ConnectionNotFound.into())
    );
    assert_eq!(
        run(device.relay.disable(device.id())),
        Err(ErrorCode::NotificationsNotFound.into())
    );
    assert!(relay.calls().is_empty());
}

#[test]
fn an_unreachable_relay_blocks_only_new_endpoints() {
    let relay = RelayFixture::new();
    let device = TestDevice::on(Platform::Ios, ServiceId::Sentry, &nowhere(), &relay);
    relay.fail("RegisterDevice", 503, "unavailable");
    assert_eq!(
        device.enable(EventSource::Webhook),
        Err(ErrorCode::RelayUnreachable.into())
    );
    relay.fail("CreateEndpoint", 429, "resource_exhausted");
    assert_eq!(
        device.enable(EventSource::Webhook),
        Err(ErrorCode::RelayLimited.into())
    );
    assert!(run(device.relay.list()).unwrap().is_empty());

    device.enable(EventSource::Webhook).unwrap();
    relay.fail("UnsubscribeEndpoint", 503, "unavailable");
    let off = run(device.relay.disable(device.id())).unwrap();
    assert_eq!(off.state, NotificationState::Off);
    assert_eq!(relay.subscription_count(), 1);

    // The app ends the subscription later.
    assert_eq!(device.sync(), Ok(false));
    assert_eq!(relay.subscription_count(), 0);
}

#[test]
fn one_failed_subscription_does_not_stop_the_other_ones() {
    let relay = RelayFixture::new();
    let first = sentry(&relay);
    first.enable(EventSource::Webhook).unwrap();
    let other = json!({
        "serviceId": "sentry",
        "displayName": "Other",
        "server": { "type": "region", "region": "us" },
        "credential": { "type": "token", "token": "t" },
    });
    let other = first
        .test
        .core
        .connections()
        .create(serde_json::from_value(other).unwrap())
        .unwrap();
    run(first.relay.enable(other.id, EventSource::Webhook)).unwrap();
    let second = sentry(&relay);
    second.change(|contents| contents.merge(first.records()));

    relay.fail("SubscribeEndpoint", 429, "resource_exhausted");
    let session = run(second.relay.sync()).unwrap().unwrap();

    assert_eq!(session.failure, Some(ErrorCode::RelayLimited.into()));
    assert_eq!(relay.subscription_count(), 3);
    // The next attempt repeats only the failed one.
    let session = run(second.relay.sync()).unwrap().unwrap();
    assert_eq!(session.failure, None);
    assert_eq!(relay.subscription_count(), 4);
}

#[test]
fn another_device_subscribes_to_the_same_endpoint() {
    let relay = RelayFixture::new();
    let first = sentry(&relay);
    first.enable(EventSource::Webhook).unwrap();
    let second = TestDevice::on(Platform::Ios, ServiceId::Sentry, &nowhere(), &relay);
    second.change(|contents| contents.merge(first.records()));

    let shared = |device: &TestDevice| {
        run(device.relay.list())
            .unwrap()
            .into_iter()
            .find(|view| view.connection_id == first.id())
            .unwrap()
            .state
    };
    assert_eq!(shared(&second), NotificationState::Pending);
    assert_eq!(second.sync(), Ok(true));

    assert_eq!(shared(&second), NotificationState::Active);
    assert_eq!(relay.subscription_count(), 2);
    assert_ne!(
        first.contents().relay_device(),
        second.contents().relay_device()
    );

    // Turning it off here does not change the other device.
    run(second.relay.disable(first.id())).unwrap();
    assert_eq!(relay.subscription_count(), 1);
    assert_eq!(first.sync(), Ok(true));
    assert_eq!(shared(&first), NotificationState::Active);
    let on = run(second.relay.enable(first.id(), EventSource::Webhook)).unwrap();
    assert_eq!(on.state, NotificationState::Active);
    assert_eq!(relay.endpoint_count(), 1);
}

#[test]
fn a_forgotten_device_registers_again() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    let before = device.contents().relay_device().unwrap().device_id;

    relay.forget_devices();
    // The relay notices the old credential with the next call.
    device.change(|contents| {
        let mut relay_device = contents.relay_device().unwrap().clone();
        relay_device.contacted_at_ms = 0;
        contents.set_relay_device(Some(relay_device), 1);
    });
    assert_eq!(device.sync(), Ok(true));

    assert_ne!(device.contents().relay_device().unwrap().device_id, before);
    assert_eq!(relay.subscription_count(), 1);
    assert_eq!(device.state(), NotificationState::Active);
}

#[test]
fn a_device_contacts_the_relay_after_some_days() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    device.sync().unwrap();
    assert_eq!(relay.count("SubscribeEndpoint"), 0);

    let set_contact = |at| {
        device.change(|contents| {
            let mut relay_device = contents.relay_device().unwrap().clone();
            relay_device.contacted_at_ms = at;
            contents.set_relay_device(Some(relay_device), 1);
        });
    };
    set_contact(now_ms() - CONTACT_INTERVAL_MS);
    device.sync().unwrap();
    device.sync().unwrap();

    assert_eq!(relay.count("SubscribeEndpoint"), 1);
}

#[test]
fn a_lost_endpoint_needs_a_new_setup() {
    let relay = RelayFixture::new();
    let first = sentry(&relay);
    first.enable(EventSource::Webhook).unwrap();
    let second = sentry(&relay);
    second.change(|contents| {
        contents.delete_connection(second.id(), now_ms());
        contents.merge(first.records());
    });
    relay.forget_endpoints();

    assert_eq!(second.sync(), Ok(false));
    assert_eq!(second.state(), NotificationState::Missing);
    // The app does not ask again and again.
    assert_eq!(second.sync(), Ok(false));
    assert_eq!(relay.count("SubscribeEndpoint"), 1);
    assert_eq!(
        run(second.relay.enable(first.id(), EventSource::Webhook)),
        Err(ErrorCode::NotificationsExist.into())
    );

    run(second.relay.delete(first.id(), "Fixture".to_owned())).unwrap();
    let new = run(second.relay.enable(first.id(), EventSource::Webhook)).unwrap();
    assert_eq!(new.state, NotificationState::Active);
}

#[test]
fn deleting_notifications_checks_the_name_and_deletes_the_endpoint() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();

    assert_eq!(
        run(device.relay.delete(device.id(), "Other".to_owned())),
        Err(ErrorCode::ResourceChanged.into())
    );
    assert_eq!(relay.endpoint_count(), 1);

    // The user turned them off on this device, but deletes them for all.
    run(device.relay.disable(device.id())).unwrap();
    run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();
    assert_eq!(relay.endpoint_count(), 0);
    assert_eq!(relay.count("DeleteEndpoint"), 1);
    assert_eq!(
        run(device.relay.delete(device.id(), "Fixture".to_owned())),
        Err(ErrorCode::NotificationsNotFound.into())
    );
}

#[test]
fn the_only_device_can_turn_notifications_off_and_on() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();

    let off = run(device.relay.disable(device.id())).unwrap();
    assert_eq!(off.state, NotificationState::Off);
    // The endpoint still exists, but the device needs no stream.
    assert_eq!(relay.endpoint_count(), 1);
    assert_eq!(device.sync(), Ok(false));
    let on = device.enable(EventSource::Webhook).unwrap();
    assert_eq!(on.state, NotificationState::Active);

    // iOS shows every event, so the subscription must end, and the endpoint
    // with it.
    let ios = TestDevice::on(Platform::Ios, ServiceId::Sentry, &nowhere(), &relay);
    ios.enable(EventSource::Webhook).unwrap();
    run(ios.relay.disable(ios.id())).unwrap();
    assert_eq!(relay.endpoint_count(), 1);
    let lost = ios.enable(EventSource::Webhook).unwrap();
    assert_eq!(lost.state, NotificationState::Missing);
}

#[test]
fn a_deletion_without_the_relay_ends_the_subscription_later() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    relay.fail("DeleteEndpoint", 503, "unavailable");

    run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();
    assert!(run(device.relay.list()).unwrap().is_empty());
    assert_eq!(relay.endpoint_count(), 1);

    assert_eq!(device.sync(), Ok(false));
    assert_eq!(relay.endpoint_count(), 0);
}

#[test]
fn another_relay_replaces_the_device() {
    let (old, new) = (RelayFixture::new(), RelayFixture::new());
    let device = sentry(&old);
    device.enable(EventSource::Webhook).unwrap();
    let select = |url: &Url, accept: bool| {
        run(device.relay.select(Some(ServerInput::Url {
            url: url.to_string(),
            accept_insecure_http: accept,
        })))
    };
    assert_eq!(
        select(&new.url, false),
        Err(ErrorCode::InsecureHttpNotAccepted.into())
    );

    let info = select(&new.url, true).unwrap();

    assert_eq!((&info.address.url, info.is_default), (&new.url, false));
    assert_eq!(device.state(), NotificationState::OtherRelay);
    eventually("the old relay deletes the device", || {
        old.count("DeleteDevice") == 1
    });
    assert_eq!(device.sync(), Ok(false));
    assert!(new.calls().is_empty());

    run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();
    device.enable(EventSource::Webhook).unwrap();
    assert_eq!(new.endpoint_count(), 1);

    assert!(run(device.relay.select(None)).unwrap().is_default);
    assert_eq!(device.state(), NotificationState::OtherRelay);
}

#[test]
fn a_stream_shows_each_event_one_time() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.start();
    device.enable(EventSource::Webhook).unwrap();
    eventually("the stream opens", || {
        device.connection() == RelayConnection::Connected
    });

    let event = Uuid::now_v7();
    relay.send_event(event, device.id(), "First\u{202e}\n line");
    relay.send_event(Uuid::now_v7(), Uuid::now_v7(), "Foreign");
    relay.send(&json!({ "future": {} }));
    relay.break_streams();
    eventually("the app connects again", || relay.count("WatchEvents") >= 2);
    eventually("the stream opens", || {
        device.connection() == RelayConnection::Connected
    });
    // The relay did not see that the first event arrived.
    relay.send_event(event, device.id(), "First");
    relay.send_event(Uuid::now_v7(), device.id(), "Second");

    eventually("both events", || {
        device.notifier.shown.lock().unwrap().len() >= 2
    });
    let shown = |title: &str| (title.to_owned(), "Fixture".to_owned());
    assert_eq!(
        device.notifier.take(),
        [shown("First line"), shown("Second")]
    );

    run(device.relay.disable(device.id())).unwrap();
    eventually("the stream ends", || {
        device.connection() == RelayConnection::Idle
    });
}

#[test]
fn an_event_that_was_not_shown_can_arrive_again() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    let event = || {
        Message::Event(Event {
            event_id: Uuid::from_u128(7),
            connection_id: device.id(),
            title: "Broken".to_owned(),
        })
    };

    *device.notifier.fails.lock().unwrap() = true;
    run(device.relay.receive(event()));
    *device.notifier.fails.lock().unwrap() = false;
    run(device.relay.receive(event()));
    run(device.relay.receive(event()));

    assert_eq!(device.notifier.take().len(), 1);
}

#[test]
fn a_new_registration_after_a_rejected_stream() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    relay.forget_devices();

    device.start();

    eventually("the stream opens", || {
        device.connection() == RelayConnection::Connected
    });
    assert_eq!(relay.count("RegisterDevice"), 2);
    assert_eq!(relay.subscription_count(), 1);
}

#[test]
fn a_failed_relay_is_reported_and_tried_again() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    device.change(|contents| contents.set_relay_device(None, 1));
    for _ in 0..3 {
        relay.fail("RegisterDevice", 503, "unavailable");
    }

    device.start();

    eventually("a failure", || {
        run(device.relay.info()).unwrap().failure == Some(ErrorCode::RelayUnreachable.into())
            || relay.count("RegisterDevice") > 4
    });
    eventually("the stream opens", || {
        device.connection() == RelayConnection::Connected
    });
    assert_eq!(run(device.relay.info()).unwrap().failure, None);
}

#[test]
fn only_one_process_opens_a_stream() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);

    let first = device.relay.lock_stream();
    assert!(matches!(first, Some(Some(_))));
    assert!(device.relay.lock_stream().is_none());
    drop(first);
    assert!(matches!(device.relay.lock_stream(), Some(Some(_))));
}

#[test]
fn deleting_a_connection_ends_the_subscription() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.enable(EventSource::Webhook).unwrap();
    device.start();
    eventually("the stream opens", || {
        device.connection() == RelayConnection::Connected
    });

    device.test.core.delete_connection(device.id()).unwrap();
    device.relay.wake();

    eventually("the endpoint is deleted", || relay.endpoint_count() == 0);
    let json = serde_json::to_string(&device.contents()).unwrap();
    assert!(!json.contains("subscription-"), "{json}");
}

fn sitemaps(items: &[(&str, u32, u32)]) -> String {
    let items: Vec<_> = items
        .iter()
        .map(|(path, errors, warnings)| {
            json!({ "path": path, "errors": errors.to_string(), "warnings": warnings.to_string() })
        })
        .collect();
    ok(json!({ "sitemap": items }))
}

fn sites(ids: &[&str]) -> String {
    let sites: Vec<_> = ids
        .iter()
        .map(|id| json!({ "siteUrl": id, "permissionLevel": "siteOwner" }))
        .collect();
    ok(json!({ "siteEntry": sites }))
}

/// Enables check requests and waits for the first check.
fn checked(service_id: ServiceId, relay: &RelayFixture, service: &Fixture) -> TestDevice {
    let device = TestDevice::new(service_id, &service.url, relay);
    device.enable(EventSource::CheckRequest).unwrap();
    eventually("the first check", || {
        device.relay.0.state.baseline(device.id()).is_some()
    });
    device
}

#[test]
fn a_check_shows_only_new_sitemap_problems() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        // The problems that exist at the start are not new.
        sites(&["a"]),
        sitemaps(&[("a/1", 2, 0)]),
        // One problem more, a new sitemap and a new site.
        sites(&["a", "b"]),
        sitemaps(&[("a/1", 3, 1), ("a/2", 1, 0)]),
        sitemaps(&[("b/1", 5, 5)]),
        // One site fails.
        sites(&["a", "b"]),
        respond(500, &[], ""),
        sitemaps(&[("b/1", 6, 5)]),
        // The result of the failed site stayed.
        sites(&["a", "b"]),
        sitemaps(&[("a/1", 3, 1), ("a/2", 1, 0)]),
        sitemaps(&[("b/1", 0, 0)]),
    ]);
    let device = checked(ServiceId::SearchConsole, &relay, &service);
    assert!(device.notifier.take().is_empty());
    run(device.relay.set_texts(texts())).unwrap();
    let shown = |resource: &str, text: &str| (resource.to_owned(), text.to_owned());

    device.check();
    assert_eq!(
        device.notifier.take(),
        [
            shown("a/1", "sitemap errors"),
            shown("a/1", "sitemap warnings"),
            shown("a/2", "sitemap errors"),
        ]
    );
    device.check();
    assert_eq!(device.notifier.take(), [shown("b/1", "sitemap errors")]);
    device.check();
    assert!(device.notifier.take().is_empty());
}

#[test]
fn a_check_shows_nothing_after_the_user_turned_it_off() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        sites(&["a"]),
        sitemaps(&[]),
        sites(&["a"]),
        sitemaps(&[("a/1", 1, 0)]),
    ]);
    let device = checked(ServiceId::SearchConsole, &relay, &service);
    let (other, id) = (device.relay.clone(), device.id());
    service.during(3, move || {
        run(other.disable(id)).unwrap();
    });

    device.check();

    assert_eq!(device.state(), NotificationState::Off);
    assert_eq!(service.received().len(), 4);
    assert!(device.notifier.take().is_empty());
}

#[test]
fn a_rejected_notification_appears_after_the_next_check() {
    let relay = RelayFixture::new();
    let broken = || [sites(&["a"]), sitemaps(&[("a/1", 3, 1), ("a/2", 1, 0)])];
    let mut responses = vec![sites(&["a"]), sitemaps(&[("a/1", 2, 0)])];
    for _ in 0..3 {
        responses.extend(broken());
    }
    let service = Fixture::new(responses);
    let device = checked(ServiceId::SearchConsole, &relay, &service);

    *device.notifier.fails.lock().unwrap() = true;
    device.check();
    assert!(device.notifier.take().is_empty());
    *device.notifier.fails.lock().unwrap() = false;
    device.check();
    assert_eq!(device.notifier.take().len(), 3);
    device.check();
    assert!(device.notifier.take().is_empty());
}

#[test]
fn a_check_stops_at_a_rate_limit_after_another_failure() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        sites(&["a", "b", "c"]),
        sitemaps(&[]),
        sitemaps(&[]),
        sitemaps(&[]),
        sites(&["a", "b", "c"]),
        respond(500, &[], ""),
        respond(429, &[], ""),
        // The app must not ask for this one.
        sitemaps(&[]),
    ]);
    let device = checked(ServiceId::SearchConsole, &relay, &service);

    device.check();

    assert_eq!(service.received().len(), 7);
}

#[test]
fn a_check_shows_a_changed_project_status() {
    let relay = RelayFixture::new();
    let projects = |items: &[(&str, &str)]| {
        let items: Vec<_> = items
            .iter()
            .map(
                |(id, status)| json!({ "ref": id, "name": format!("Shop {id}"), "status": status }),
            )
            .collect();
        ok(Value::Array(items))
    };
    let service = Fixture::new(vec![
        projects(&[("a", "ACTIVE_HEALTHY"), ("b", "INACTIVE")]),
        projects(&[("a", "RESTARTING"), ("b", "INACTIVE"), ("c", "INIT_FAILED")]),
        projects(&[
            ("a", "ACTIVE_HEALTHY"),
            ("b", "INACTIVE"),
            ("c", "INIT_FAILED"),
        ]),
        projects(&[("a", "ACTIVE_UNHEALTHY"), ("b", "SOMETHING_NEW")]),
        respond(401, &[], ""),
        projects(&[("a", "ACTIVE_HEALTHY"), ("b", "INACTIVE")]),
    ]);
    let device = checked(ServiceId::Supabase, &relay, &service);

    for _ in 0..2 {
        device.check();
        assert!(device.notifier.take().is_empty());
    }
    device.check();
    // Without translated texts, the notification names the connection.
    let shown = |text: &str| [("Shop a".to_owned(), text.to_owned())];
    assert_eq!(device.notifier.take(), shown("Fixture"));
    run(device.relay.set_texts(texts())).unwrap();
    // The cached data of a failed request is not a result.
    device.check();
    assert!(device.notifier.take().is_empty());
    device.check();
    assert_eq!(device.notifier.take(), shown("healthy"));
}

#[test]
fn the_relay_cannot_choose_what_the_app_reads() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![]);
    let device = TestDevice::new(ServiceId::Supabase, &service.url, &relay);

    device.check();
    device.enable(EventSource::Webhook).unwrap();
    device.check();

    assert!(service.received().is_empty());
}

#[test]
fn a_mobile_device_handles_pushes() {
    let relay = RelayFixture::new();
    let push = |device: &TestDevice, id: Uuid| {
        let data = HashMap::from(
            [
                ("kind", "event"),
                ("event_id", &id.to_string()),
                ("connection_id", &device.id().to_string()),
                ("title", "Broken"),
            ]
            .map(|(key, value)| (key.to_owned(), value.to_owned())),
        );
        run(device.relay.receive_push(&data));
    };
    let mobile = |platform| {
        let device = TestDevice::on(platform, ServiceId::Sentry, &nowhere(), &relay);
        *device.tokens.0.lock().unwrap() = Some("first");
        device.enable(EventSource::Webhook).unwrap();
        device
    };

    let android = mobile(Platform::Android);
    let id = Uuid::now_v7();
    push(&android, id);
    push(&android, id);
    assert_eq!(android.notifier.take().len(), 1);
    // iOS shows the push itself.
    let ios = mobile(Platform::Ios);
    push(&ios, Uuid::now_v7());
    assert!(ios.notifier.take().is_empty());

    assert_eq!(relay.count("UpdatePushToken"), 0);
    *ios.tokens.0.lock().unwrap() = Some("second");
    ios.start();
    ios.relay.wake();
    eventually("the relay gets the new token", || {
        relay.count("UpdatePushToken") == 1
    });
    assert_eq!(relay.count("WatchEvents"), 0);
}

#[test]
fn a_push_starts_a_check() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        sites(&["a"]),
        sitemaps(&[]),
        sites(&["a"]),
        sitemaps(&[("a/1", 1, 0)]),
    ]);
    let device = checked(ServiceId::SearchConsole, &relay, &service);
    let data = HashMap::from([
        ("kind".to_owned(), "check".to_owned()),
        ("check_id".to_owned(), Uuid::now_v7().to_string()),
        ("connection_ids".to_owned(), device.id().to_string()),
    ]);

    run(device.relay.receive_push(&data));
    // The same request again changes nothing.
    run(device.relay.receive_push(&data));

    assert_eq!(service.received().len(), 4);
    assert_eq!(device.notifier.take().len(), 1);
}

#[test]
fn logs_contain_no_secret_and_no_text() {
    let relay = RelayFixture::new();
    let device = sentry(&relay);
    device.tokens.0.lock().unwrap().replace("push-secret");

    let logs = capture_logs(|| {
        device.enable(EventSource::Webhook).unwrap();
        run(device.relay.receive(Message::Event(Event {
            event_id: Uuid::now_v7(),
            connection_id: device.id(),
            title: "secret title".to_owned(),
        })));
        relay.fail("DeleteEndpoint", 503, "unavailable");
        run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();
        relay.fail("RegisterDevice", 500, "internal");
        device.change(|contents| contents.set_relay_device(None, 1));
        device.enable(EventSource::Webhook).unwrap_err();
    });

    assert!(logs.contains("operation=NotificationsEnable"), "{logs}");
    assert!(logs.contains("operation=NotificationShow"), "{logs}");
    assert!(logs.contains("failure=RelayFailed"), "{logs}");
    for private in ["secret", "endpoint-", "subscription-", "device-", "Fixture"] {
        assert!(!logs.contains(private), "{private} in {logs}");
    }
    assert!(!logs.contains(relay.url.as_str()), "{logs}");
}

fn supabase_project() -> String {
    ok(json!([{ "ref": "abc", "name": "Shop", "status": "ACTIVE_HEALTHY" }]))
}

fn supabase_target() -> RegistrationTarget {
    serde_json::from_value(json!({ "type": "supabase-project", "projectId": "abc" })).unwrap()
}

#[test]
fn a_registration_is_stored_and_removed_with_the_notifications() {
    let relay = RelayFixture::new();
    let created = |id: &str| respond(201, &[], &json!({ "data": { "id": id } }).to_string());
    let service = Fixture::new(vec![
        supabase_project(),
        created("e1"),
        supabase_project(),
        created("e2"),
        ok(json!({})),
        respond(403, &[], "{}"),
    ]);
    let device = TestDevice::new(ServiceId::Supabase, &service.url, &relay);
    let register = || {
        run(device
            .relay
            .register(device.id(), supabase_target(), "Shop".to_owned()))
    };
    assert_eq!(register(), Err(ErrorCode::NotificationsNotFound.into()));
    device.enable(EventSource::Webhook).unwrap();
    register().unwrap();
    let both = register().unwrap();

    let url = run(device.relay.url(device.id())).unwrap().url;
    assert!(url.starts_with(&format!("{}v1/hooks/endpoint-", relay.url)));
    assert!(service.received()[1].body.contains(&url));
    // Only the manual path returns the URL.
    let json = serde_json::to_string(&both).unwrap();
    assert!(!json.contains("endpoint-"), "{json}");

    let [first, second] = &both.registrations[..] else {
        panic!("{both:?}");
    };
    let unregister =
        |id: Uuid, name: &str| run(device.relay.unregister(device.id(), id, name.to_owned()));
    assert_eq!(
        unregister(first.id, "Other"),
        Err(ErrorCode::ResourceChanged.into())
    );
    assert_eq!(unregister(first.id, "Shop").unwrap().registrations.len(), 1);
    assert_eq!(
        unregister(first.id, "Shop"),
        Err(ErrorCode::RegistrationNotFound.into())
    );

    let deleted = run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();
    assert_eq!(deleted.remaining.len(), 1);
    assert_eq!(deleted.remaining[0].registration, *second);
    assert_eq!(
        deleted.remaining[0].failure.code,
        ErrorCode::PermissionDenied
    );
    assert!(run(device.relay.list()).unwrap().is_empty());
}

#[test]
fn a_registration_at_another_server_is_reported() {
    let relay = RelayFixture::new();
    let project = json!({ "id": "1", "slug": "web", "name": "Web" });
    let old = Fixture::new(vec![ok(project), ok(json!({ "id": 7 }))]);
    let new = Fixture::new(vec![ok(json!([])), ok(json!([]))]);
    let device = TestDevice::new(ServiceId::Glitchtip, &old.url, &relay);
    device.enable(EventSource::Webhook).unwrap();
    let target = json!({ "type": "issue-project", "organization": "acme", "project": "web" });
    let target = serde_json::from_value(target).unwrap();
    let registered = run(device.relay.register(device.id(), target, "Web".to_owned())).unwrap();
    let moved = json!({
        "server": { "type": "url", "url": new.url, "acceptInsecureHttp": true },
        "credential": { "type": "token", "token": "new" },
    });
    device
        .test
        .core
        .update_connection(device.id(), serde_json::from_value(moved).unwrap())
        .unwrap();

    let failure = ErrorCode::ResourceChanged;
    let id = registered.registrations[0].id;
    let result = run(device.relay.unregister(device.id(), id, "Web".to_owned()));
    assert_eq!(result, Err(failure.into()));
    let deleted = run(device.relay.delete(device.id(), "Fixture".to_owned())).unwrap();

    assert_eq!(deleted.remaining.len(), 1);
    assert_eq!(deleted.remaining[0].failure.code, failure);
    assert!(new.received().is_empty());
}

#[test]
fn a_registration_of_a_deleted_connection_is_removed() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        supabase_project(),
        respond(201, &[], &json!({ "data": { "id": "e1" } }).to_string()),
        ok(json!({})),
    ]);
    let device = TestDevice::new(ServiceId::Supabase, &service.url, &relay);
    device.enable(EventSource::Webhook).unwrap();
    let (core, id) = (device.test.core.clone(), device.id());
    service.during(1, move || {
        core.delete_connection(id).unwrap();
    });

    let result = run(device
        .relay
        .register(id, supabase_target(), "Shop".to_owned()));

    assert!(result.is_err());
    let last = service.received().pop().unwrap();
    assert!(last.line.starts_with("DELETE ") && last.line.ends_with("/e1"));
    assert!(last.authorization.is_some());
}

#[test]
fn supabase_without_webhooks_changes_to_check_requests() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![
        supabase_project(),
        respond(403, &[], r#"{ "error": { "code": "access_disabled" } }"#),
        // The first check.
        supabase_project(),
    ]);
    let device = TestDevice::new(ServiceId::Supabase, &service.url, &relay);
    device.enable(EventSource::Webhook).unwrap();

    let result = run(device
        .relay
        .register(device.id(), supabase_target(), "Shop".to_owned()))
    .unwrap();

    assert_eq!(result.event_source, EventSource::CheckRequest);
    assert_eq!(result.state, NotificationState::Active);
    assert!(result.registrations.is_empty());
    assert_eq!(relay.endpoint_count(), 1);
    // A check request has no URL.
    assert_eq!(
        run(device.relay.url(device.id())).err(),
        Some(ErrorCode::NotificationsExist.into())
    );
}

#[test]
fn another_service_without_a_registration_keeps_its_endpoint() {
    let relay = RelayFixture::new();
    let service = Fixture::new(vec![ok(json!({}))]);
    let device = TestDevice::new(ServiceId::Grafana, &service.url, &relay);
    device.enable(EventSource::Webhook).unwrap();
    let target = serde_json::from_value(json!({ "type": "grafana-contact-point" })).unwrap();

    let result = run(device
        .relay
        .register(device.id(), target, "DeliDev".to_owned()));

    assert_eq!(result, Err(ErrorCode::RegistrationUnavailable.into()));
    assert_eq!(device.state(), NotificationState::Active);
    assert!(run(device.relay.url(device.id())).is_ok());
}
