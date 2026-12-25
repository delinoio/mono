// SPDX-License-Identifier: Apache-2.0

use std::{
    collections::VecDeque,
    io::Write,
    net::{TcpListener, TcpStream},
    thread,
};

use serde_json::json;
use url::Url;

use super::*;
use crate::{
    http::testing::{read_request, respond},
    operation::testing::capture_logs,
    relay::testing::{RelayFixture, TestDevice, eventually},
    service::ServiceId,
    vault::passphrase::TEST_COST,
};

const PASSPHRASE: &str = "correct horse battery";

fn run<T>(future: impl Future<Output = T>) -> T {
    tauri::async_runtime::block_on(future)
}

type Hook = Box<dyn FnOnce(&mut DriveState) + Send>;

#[derive(Default)]
struct DriveState {
    /// ID, revision and content, the oldest file first.
    files: Vec<(String, u32, Vec<u8>)>,
    calls: Vec<String>,
    /// Runs before the first later call whose line contains the text.
    hooks: VecDeque<(&'static str, Hook)>,
    failure: Option<u16>,
}

impl DriveState {
    fn add(&mut self, content: Vec<u8>) -> String {
        let id = format!("file-{}", Uuid::now_v7());
        self.files.push((id.clone(), 1, content));
        id
    }

    fn write(&mut self, content: Vec<u8>) {
        let file = &mut self.files[0];
        file.1 += 1;
        file.2 = content;
    }

    fn handle(&mut self, line: &str, body: &str) -> (u16, String) {
        let hook = self
            .hooks
            .iter()
            .position(|(text, _)| line.contains(text))
            .and_then(|index| self.hooks.remove(index));
        if let Some((_, hook)) = hook {
            hook(self);
        }
        self.calls.push(line.to_owned());
        if let Some(status) = self.failure {
            return (status, "{}".to_owned());
        }

        let (method, target) = line.split_once(' ').unwrap();
        let url = Url::parse("http://drive.test")
            .unwrap()
            .join(target)
            .unwrap();
        let view = |(id, revision, _): &(String, u32, Vec<u8>)| json!({ "id": id, "headRevisionId": revision.to_string() });
        let path = url.path();
        if path == "/token" {
            let token =
                json!({ "access_token": "access-secret", "refresh_token": "refresh-secret" });
            return (200, token.to_string());
        }
        if path == "/drive/v3/about" {
            return (
                200,
                json!({ "user": { "emailAddress": "a@example.test" } }).to_string(),
            );
        }
        match (method, path) {
            ("GET", "/drive/v3/files") => {
                let files: Vec<_> = self
                    .files
                    .iter()
                    .enumerate()
                    .map(|(index, file)| {
                        let mut view = view(file);
                        view["createdTime"] = json!(format!("2026-12-25T00:00:{index:02}.000Z"));
                        view
                    })
                    .collect();
                return (200, json!({ "files": files }).to_string());
            }
            ("POST", "/upload/drive/v3/files") => {
                assert!(body.contains("appDataFolder"));
                let content = body.split("\r\n\r\n").nth(2).unwrap();
                let content = content.split("\r\n--").next().unwrap();
                self.add(content.as_bytes().to_vec());
                return (200, view(self.files.last().unwrap()).to_string());
            }
            _ => {}
        }
        let id = path.rsplit('/').next().unwrap();
        let Some(index) = self.files.iter().position(|(other, ..)| other == id) else {
            return (404, "{}".to_owned());
        };
        match method {
            "DELETE" => {
                self.files.remove(index);
                (204, String::new())
            }
            "PATCH" => {
                self.files[index].1 += 1;
                self.files[index].2 = body.as_bytes().to_vec();
                (200, view(&self.files[index]).to_string())
            }
            _ if url.query() == Some("alt=media") => {
                (200, String::from_utf8(self.files[index].2.clone()).unwrap())
            }
            _ => (200, view(&self.files[index]).to_string()),
        }
    }
}

/// Google Drive and the token endpoint of Google.
#[derive(Clone)]
struct DriveFixture {
    url: Url,
    state: Arc<Mutex<DriveState>>,
}

impl DriveFixture {
    fn new() -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let fixture = Self {
            url: format!("http://{}/", listener.local_addr().unwrap())
                .parse()
                .unwrap(),
            state: Arc::default(),
        };
        let drive = fixture.clone();
        thread::spawn(move || {
            for connection in listener.incoming() {
                let drive = drive.clone();
                thread::spawn(move || {
                    let mut connection: TcpStream = connection.unwrap();
                    let request = read_request(&connection);
                    let (status, body) = drive
                        .state
                        .lock()
                        .unwrap()
                        .handle(&request.line, &request.body);
                    let _ = connection.write_all(respond(status, &[], &body).as_bytes());
                });
            }
        });
        fixture
    }

    fn change<T>(&self, change: impl FnOnce(&mut DriveState) -> T) -> T {
        change(&mut self.state.lock().unwrap())
    }

    fn content(&self) -> Vec<u8> {
        self.change(|state| state.files[0].2.clone())
    }

    fn count(&self, method: &str) -> usize {
        self.change(|state| {
            let is_match = |line: &&String| line.starts_with(method);
            state.calls.iter().filter(is_match).count()
        })
    }

    fn before(&self, call: &'static str, hook: impl FnOnce(&mut DriveState) + Send + 'static) {
        self.change(|state| state.hooks.push_back((call, Box::new(hook))));
    }
}

/// An installation that signed in to the drive.
struct Device {
    sync: SettingsSync,
    device: TestDevice,
}

impl Device {
    fn new(drive: &DriveFixture) -> Self {
        let device = TestDevice::new(ServiceId::Grafana, &drive.url, &RelayFixture::new());
        let timing = SyncTiming {
            settle: Duration::from_millis(5),
            interval: Duration::from_secs(60),
            min_delay: Duration::from_millis(5),
        };
        let core = device.test.core.clone();
        let sync = SettingsSync::new(core, device.relay.clone(), TEST_COST, timing);
        let this = Self { sync, device };
        this.sign_in();
        this
    }

    fn sign_in(&self) {
        let account = json!({
            "grant": {
                "id": Uuid::now_v7(),
                "access": "read",
                "accessToken": "access-secret",
                "refreshToken": "refresh-secret",
            },
            "account": "a@example.test",
        });
        let settings = serde_json::from_value(account).unwrap();
        self.change(|contents| contents.set_settings_sync(Some(settings), 1));
    }

    fn change(&self, change: impl FnOnce(&mut Contents)) {
        let vault = self.device.test.core.connections().vault();
        vault
            .update(|contents| {
                change(contents);
                Ok::<_, CommandError>(())
            })
            .unwrap();
    }

    fn contents(&self) -> Contents {
        self.device.test.core.connections().vault().read().unwrap()
    }

    fn id(&self) -> Uuid {
        self.device.test.connection_id
    }

    fn rename(&self, id: Uuid, name: &str) {
        let changes = serde_json::from_value(json!({ "displayName": name })).unwrap();
        self.device
            .test
            .core
            .update_connection(id, changes)
            .unwrap();
    }

    fn names(&self) -> Vec<String> {
        self.contents()
            .connections()
            .map(|(_, body)| body.display_name.clone())
            .collect()
    }

    fn set_up(&self, passphrase: &str) -> Result<SyncStatus, CommandError> {
        run(self.sync.set_up(Secret::new(passphrase)))
    }

    fn unlock(&self, passphrase: &str) -> Result<SyncStatus, CommandError> {
        run(self.sync.unlock(Secret::new(passphrase)))
    }

    fn sync(&self) -> Result<SyncStatus, CommandError> {
        run(self.sync.sync())
    }
}

/// Two devices that share a copy.
fn pair(drive: &DriveFixture) -> (Device, Device) {
    let (first, second) = (Device::new(drive), Device::new(drive));
    first.set_up(PASSPHRASE).unwrap();
    second.unlock(PASSPHRASE).unwrap();
    first.sync().unwrap();
    (first, second)
}

fn code<T: std::fmt::Debug>(result: Result<T, CommandError>) -> ErrorCode {
    result.unwrap_err().code
}

#[test]
fn a_new_device_gets_the_vault_with_the_passphrase() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);

    assert_eq!(first.names().len(), 2);
    assert_eq!(
        first.contents().synced_records(),
        second.contents().synced_records()
    );
    assert!(second.contents().credential(first.id()).is_some());
    let status = run(second.sync.read()).unwrap();
    assert_eq!(status.state, SyncState::On);
    assert!(status.last_synced_at_ms.is_some());
    assert_eq!(status.copy_exists, Some(true));

    // Equal copies need no write.
    let writes = drive.count("PATCH");
    first.sync().unwrap();
    second.sync().unwrap();
    assert_eq!(drive.count("PATCH"), writes);
}

#[test]
fn the_copy_hides_its_content_and_has_no_record_of_a_device() {
    let drive = DriveFixture::new();
    let device = Device::new(&drive);
    run(device
        .device
        .relay
        .enable(device.id(), crate::relay::EventSource::Webhook))
    .unwrap();

    device.set_up(PASSPHRASE).unwrap();

    let copy = drive.content();
    let text = String::from_utf8(copy.clone()).unwrap();
    for private in [PASSPHRASE, "Fixture", "secret", "a@example.test"] {
        assert!(!text.contains(private), "{private}");
    }
    let wraps = passphrase::copy_key_wraps(&copy).unwrap();
    let key = passphrase::unwrap_key(&wraps, PASSPHRASE).unwrap();
    let records = passphrase::open_copy(&key, &copy).unwrap();
    let json = serde_json::to_string(&records).unwrap();
    // The other device subscribes with the synced endpoint.
    assert!(json.contains("notification-endpoint"), "{json}");
    for local in [
        "relay-device",
        "settings-sync",
        "refresh-secret",
        "\"device\"",
    ] {
        assert!(!json.contains(local), "{local} in {json}");
    }
}

#[test]
fn a_wrong_passphrase_changes_nothing() {
    let drive = DriveFixture::new();
    let (first, second) = (Device::new(&drive), Device::new(&drive));
    assert_eq!(code(second.unlock(PASSPHRASE)), ErrorCode::SyncCopyMissing);
    assert_eq!(
        first.set_up("too short"),
        Err(CommandError::invalid(Field::Passphrase))
    );
    first.set_up(PASSPHRASE).unwrap();
    let (copy, before) = (drive.content(), second.contents());

    assert_eq!(
        code(second.unlock("correct horse batterx")),
        ErrorCode::SyncPassphraseWrong
    );
    assert_eq!(code(second.set_up(PASSPHRASE)), ErrorCode::SyncCopyExists);
    assert_eq!(code(second.sync()), ErrorCode::SyncNotSetUp);

    assert_eq!(second.contents(), before);
    assert_eq!(drive.content(), copy);
    assert_eq!(drive.change(|state| state.files.len()), 1);
}

#[test]
fn a_copy_that_the_app_cannot_read_stays() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    let intact = drive.content();
    let mut truncated = intact.clone();
    truncated.truncate(intact.len() / 2);
    let mut envelope: Value = serde_json::from_slice(&intact).unwrap();
    envelope["version"] = 2.into();
    let newer = serde_json::to_vec(&envelope).unwrap();
    let foreign = {
        let key = VaultKey::generate().unwrap();
        let wrap = passphrase::wrap_key(&key, "another passphrase", TEST_COST).unwrap();
        passphrase::seal_copy(&key, vec![wrap], Vec::new()).unwrap()
    };
    first.rename(first.id(), "Changed");

    for (content, expected) in [
        (truncated, ErrorCode::SyncCopyUnreadable),
        (Vec::new(), ErrorCode::SyncCopyUnreadable),
        (newer, ErrorCode::SyncUnsupportedVersion),
        (foreign.clone(), ErrorCode::SyncCopyUnreadable),
    ] {
        drive.change(|state| state.write(content.clone()));
        assert_eq!(code(first.sync()), expected);
        assert_eq!(drive.content(), content);
        let status = run(first.sync.read()).unwrap();
        assert_eq!(status.failure.unwrap().code, expected);
    }

    // The user knows the passphrase of the new copy.
    first.unlock("another passphrase").unwrap();
    assert_ne!(drive.content(), foreign);
    assert!(first.names().contains(&"Changed".to_owned()));
}

#[test]
fn a_concurrent_write_is_merged_and_not_lost() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    first.rename(first.id(), "From first");
    second.rename(second.id(), "From second");
    // The second device writes after the first one read the copy and before it
    // checks the revision.
    let content = {
        let settings = second.contents().settings_sync().cloned().unwrap();
        let copy = settings.copy.unwrap();
        let key = VaultKey::from_secret(&copy.key).unwrap();
        seal(&key, copy.key_wraps, &second.contents()).unwrap()
    };
    drive.before("fields=id%2CheadRevisionId", move |state| {
        state.write(content);
    });

    first.sync().unwrap();
    second.sync().unwrap();

    for device in [&first, &second] {
        let names = device.names();
        assert!(names.contains(&"From first".to_owned()), "{names:?}");
        assert!(names.contains(&"From second".to_owned()), "{names:?}");
    }
}

#[test]
fn a_write_that_was_lost_is_repeated() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    let old = drive.content();
    first.rename(first.id(), "From first");
    first.sync().unwrap();
    // Drive has no conditional write, so another device can replace the copy
    // immediately after its own check.
    drive.change(|state| state.write(old));

    second.sync().unwrap();
    assert!(!second.names().contains(&"From first".to_owned()));
    first.sync().unwrap();
    second.sync().unwrap();

    assert!(second.names().contains(&"From first".to_owned()));
}

#[test]
fn endless_changes_end_with_a_conflict() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    first.rename(first.id(), "Changed");
    for _ in 0..MAX_ATTEMPTS {
        drive.before("fields=id%2CheadRevisionId", |state| {
            let same = state.files[0].2.clone();
            state.write(same);
        });
    }
    let writes = drive.count("PATCH");

    assert_eq!(code(first.sync()), ErrorCode::SyncConflict);
    assert_eq!(drive.count("PATCH"), writes);
    first.sync().unwrap();
}

#[test]
fn a_deleted_connection_disappears_on_the_other_device() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    let id = first.id();
    let cache = second.device.test.directory.0.join("cache");
    std::fs::create_dir_all(cache.join(id.to_string())).unwrap();

    first.device.test.core.delete_connection(id).unwrap();
    first.sync().unwrap();
    second.sync().unwrap();

    assert!(second.contents().connection(id).is_none());
    assert!(second.contents().credential(id).is_none());
    assert!(!cache.join(id.to_string()).exists());
}

#[test]
fn a_merge_never_uses_a_credential_for_another_server() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    let form = |host: &str, token: &str| {
        json!({
            "server": { "type": "url", "url": format!("https://{host}.test") },
            "credential": { "type": "token", "token": token },
        })
    };
    let mut new = form("old", "old-1");
    new["serviceId"] = json!("grafana");
    new["displayName"] = json!("Metrics");
    let connections = |device: &Device| device.device.test.core.connections().clone();
    let created = connections(&first)
        .create(serde_json::from_value(new).unwrap())
        .unwrap();
    first.sync().unwrap();
    second.sync().unwrap();
    let update = |device: &Device, changes: Value| {
        thread::sleep(Duration::from_millis(5));
        connections(device)
            .update(created.id, serde_json::from_value(changes).unwrap())
            .unwrap();
    };

    // Both devices are offline. The later change is a new token for the old
    // server.
    update(&first, form("new", "new-1"));
    update(&second, form("old", "old-2"));
    first.sync().unwrap();
    second.sync().unwrap();
    first.sync().unwrap();

    for device in [&first, &second] {
        let contents = device.contents();
        let (_, connection) = contents.connection(created.id).unwrap();
        let server = serde_json::to_string(&connection.server).unwrap();
        assert!(server.contains("new.test"), "{server}");
        assert_eq!(contents.credential(created.id), None);
    }
    update(&first, form("new", "new-2"));
    first.sync().unwrap();
    second.sync().unwrap();
    assert!(second.contents().credential(created.id).is_some());
}

#[test]
fn two_devices_that_set_up_at_the_same_time_use_one_copy() {
    let drive = DriveFixture::new();
    let device = Device::new(&drive);
    drive.before("POST", |state| {
        state.add(b"the copy of another device".to_vec());
    });

    assert_eq!(code(device.set_up(PASSPHRASE)), ErrorCode::SyncCopyExists);

    assert_eq!(drive.change(|state| state.files.len()), 1);
    assert_eq!(drive.content(), b"the copy of another device");
    let status = run(device.sync.read()).unwrap();
    assert_eq!(status.state, SyncState::PassphraseNeeded);
}

#[test]
fn deleting_the_copy_needs_the_account_and_keeps_the_vault() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    let names = first.names();
    assert_eq!(
        code(run(first.sync.delete_copy("b@example.test".to_owned()))),
        ErrorCode::ResourceChanged
    );

    // The copy can also be unreadable, because the user lost the passphrase.
    drive.change(|state| state.write(b"damaged".to_vec()));
    let status = run(first.sync.delete_copy("a@example.test".to_owned())).unwrap();

    assert_eq!(status.state, SyncState::PassphraseNeeded);
    assert_eq!(status.copy_exists, Some(false));
    assert_eq!(first.names(), names);
    // The other device does not bring the copy back.
    assert_eq!(code(second.sync()), ErrorCode::SyncCopyMissing);
    assert!(drive.change(|state| state.files.is_empty()));
    assert_eq!(second.names(), names);
    first.set_up("a new long passphrase").unwrap();
    assert_eq!(code(second.sync()), ErrorCode::SyncCopyUnreadable);
    second.unlock("a new long passphrase").unwrap();
}

#[test]
fn turning_sync_off_keeps_the_vault_and_the_copy() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    let (copy, names) = (drive.content(), first.names());

    let status = run(first.sync.turn_off()).unwrap();

    assert_eq!((status.state, status.account), (SyncState::Off, None));
    assert_eq!(code(first.sync()), ErrorCode::SyncNotSetUp);
    assert_eq!((drive.content(), first.names()), (copy, names));
    let json = serde_json::to_string(&first.contents()).unwrap();
    assert!(!json.contains("refresh-secret"), "{json}");
}

#[test]
fn an_expired_sign_in_is_reported_and_the_vault_works() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    drive.change(|state| state.failure = Some(401));

    assert_eq!(code(first.sync()), ErrorCode::CredentialExpired);
    assert_eq!(first.names().len(), 2);
    drive.change(|state| state.failure = Some(503));
    assert_eq!(code(first.sync()), ErrorCode::ServiceFailed);

    drive.change(|state| state.failure = None);
    assert_eq!(first.sync().unwrap().failure, None);
}

#[test]
fn an_expired_access_token_is_refreshed() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    first.change(|contents| {
        let mut settings = contents.settings_sync().cloned().unwrap();
        settings.grant.expires_at_ms = Some(1);
        contents.set_settings_sync(Some(settings), 1);
    });

    first.sync().unwrap();
    first.sync().unwrap();

    assert_eq!(drive.count("POST /token"), 1);
}

#[test]
fn a_refresh_keeps_a_newer_sign_in_to_another_account() {
    let drive = DriveFixture::new();
    let (first, _) = pair(&drive);
    first.change(|contents| {
        let mut settings = contents.settings_sync().cloned().unwrap();
        settings.grant.expires_at_ms = Some(1);
        contents.set_settings_sync(Some(settings), 1);
    });
    let other: SettingsSyncBody = serde_json::from_value(json!({
        "grant": {
            "id": Uuid::now_v7(),
            "access": "read",
            "accessToken": "other-access",
        },
        "account": "b@example.test",
    }))
    .unwrap();
    // Another app process signs in during the refresh.
    let core = first.device.test.core.clone();
    let stored = other.clone();
    drive.before("POST /token", move |_| {
        core.connections()
            .vault()
            .update(|contents| {
                contents.set_settings_sync(Some(stored), now_ms());
                Ok::<_, CommandError>(())
            })
            .unwrap();
    });

    assert_eq!(code(first.sync()), ErrorCode::ResourceChanged);

    assert_eq!(first.contents().settings_sync(), Some(&other));
}

#[test]
fn the_background_task_sends_a_change() {
    let drive = DriveFixture::new();
    let (first, second) = pair(&drive);
    tauri::async_runtime::spawn(first.sync.clone().run());

    first.rename(first.id(), "In the background");

    eventually("the other device sees the change", || {
        second.sync().unwrap();
        second.names().contains(&"In the background".to_owned())
    });
}

#[test]
fn a_sign_in_stores_the_account_and_looks_for_a_copy() {
    let drive = DriveFixture::new();
    let device = Device::new(&drive);
    run(device.sync.turn_off()).unwrap();
    let sign_in = run(device.sync.start_sign_in()).unwrap();
    let core = device.device.test.core.clone();
    let page = core.sign_ins().page(sign_in.id).unwrap();
    let query = |name: &str| {
        let (_, value) = page.query_pairs().find(|(key, _)| key == name).unwrap();
        value.into_owned()
    };
    assert_eq!(
        query("scope"),
        "https://www.googleapis.com/auth/drive.appdata"
    );
    // The command for connections cannot take this sign-in.
    assert_eq!(
        code(run(core.finish_sign_in(sign_in.id, "Done".to_owned()))),
        ErrorCode::SignInNotFound
    );

    let callback = Url::parse(&query("redirect_uri")).unwrap();
    let state = query("state");
    let browser = thread::spawn(move || {
        let address = (callback.host_str().unwrap(), callback.port().unwrap());
        let mut connection = TcpStream::connect(address).unwrap();
        let request = format!("GET /?code=good&state={state} HTTP/1.1\r\nHost: x\r\n\r\n");
        connection.write_all(request.as_bytes()).unwrap();
        std::io::copy(&mut connection, &mut std::io::sink()).unwrap();
    });
    let status = run(device.sync.finish_sign_in(sign_in.id, "Done".to_owned())).unwrap();
    browser.join().unwrap();

    assert_eq!(status.state, SyncState::PassphraseNeeded);
    assert_eq!(status.account.as_deref(), Some("a@example.test"));
    assert_eq!(status.copy_exists, Some(false));
}

#[test]
fn logs_contain_no_private_value() {
    let drive = DriveFixture::new();
    let device = Device::new(&drive);

    let logs = capture_logs(|| {
        device.set_up(PASSPHRASE).unwrap();
        device.unlock("wrong secret passphrase").unwrap_err();
        device.sync().unwrap();
        run(device.sync.delete_copy("a@example.test".to_owned())).unwrap();
    });

    assert!(logs.contains("operation=SyncSetUp"), "{logs}");
    assert!(logs.contains("failure=SyncPassphraseWrong"), "{logs}");
    for private in [PASSPHRASE, "secret", "example.test", "file-", "Fixture"] {
        assert!(!logs.contains(private), "{private} in {logs}");
    }
}
