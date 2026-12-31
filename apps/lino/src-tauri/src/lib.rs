// SPDX-License-Identifier: Apache-2.0
#![cfg(any(
    target_os = "macos",
    windows,
    target_os = "linux",
    target_os = "ios",
    target_os = "android"
))]

mod auth;
#[cfg(any(target_os = "macos", windows))]
mod desktop;
#[cfg(not(target_os = "ios"))]
mod rustls_provider;
#[cfg(any(target_os = "macos", windows))]
pub use desktop::run;

#[cfg(all(test, target_os = "linux"))]
#[path = "desktop/service.rs"]
mod ownsand_management;

#[cfg(desktop)]
mod files;
#[cfg(desktop)]
mod main_window;

#[cfg(any(mobile, target_os = "linux"))]
#[cfg_attr(mobile, tauri::mobile_entry_point)]
#[cfg_attr(target_os = "linux", tauri_runtime_cef::cef_entry_point)]
pub fn run() {
    use tauri::Manager;

    tracing_subscriber::fmt()
        .with_max_level(tracing::Level::INFO)
        .init();
    let context = tauri::generate_context!();
    #[cfg(target_os = "linux")]
    let context = main_window::defer_creation(context);

    let builder = tauri::Builder::default();
    #[cfg(mobile)]
    let builder = builder.runtime(tauri_runtime_wry::Wry::default());
    #[cfg(target_os = "linux")]
    let builder = builder
        .runtime(tauri_runtime_cef::Cef::default())
        .plugin(tauri_plugin_notification::init());
    let app = builder
        .plugin(
            tauri_plugin_opener::Builder::new()
                .open_js_links_on_click(false)
                .build(),
        )
        .setup(|app| {
            app.manage(auth::Auth::new()?);
            #[cfg(target_os = "linux")]
            main_window::create(app)?;
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            auth::lino_status,
            auth::lino_sign_in,
            auth::lino_sign_out,
            auth::lino_rpc,
            auth::lino_open,
            #[cfg(target_os = "linux")]
            files::lino_save_file,
            #[cfg(target_os = "linux")]
            files::lino_notify,
            #[cfg(target_os = "ios")]
            share::lino_share,
            #[cfg(target_os = "ios")]
            share::lino_finish_share
        ])
        .build(context)
        .expect("cannot build Lino");
    app.run(|_app, _event| {
        #[cfg(mobile)]
        if let tauri::RunEvent::Opened { urls, .. } = _event {
            let auth = _app.state::<auth::Auth>();
            for url in urls {
                auth.login.opened(url);
            }
        }
    });
}

#[cfg(any(target_os = "ios", all(test, desktop)))]
mod share {
    use std::{
        fs, io,
        path::{Path, PathBuf},
        time::Duration,
    };

    use base64::{Engine, engine::general_purpose::STANDARD};
    use serde::{Deserialize, Serialize};
    use serde_json::{Value, json};
    use uuid::Uuid;

    const TTL: Duration = Duration::from_secs(900);

    #[derive(Serialize, Deserialize)]
    #[serde(rename_all = "camelCase")]
    enum Original {
        Text { value: String },
        Link { value: String },
        File { name: String, mime: String },
    }

    #[derive(Serialize, Deserialize)]
    struct Attempt {
        owner: String,
        requests: Vec<Uuid>,
    }

    #[derive(Serialize, Deserialize)]
    struct Manifest {
        items: Vec<Original>,
        attempt: Option<Attempt>,
    }

    struct Draft {
        id: Uuid,
        path: PathBuf,
        manifest: Manifest,
    }

    impl Draft {
        fn preview(&self) -> Value {
            let items: Vec<_> = self
                .manifest
                .items
                .iter()
                .map(|item| match item {
                    Original::Text { value } | Original::Link { value } => value,
                    Original::File { name, .. } => name,
                })
                .collect();
            json!({"id":self.id,"items":items})
        }

        fn confirm(&mut self, owner: String) -> io::Result<Vec<Uuid>> {
            if let Some(attempt) = &self.manifest.attempt {
                return Ok(attempt.requests.clone());
            }
            let manifest = self.path.join("items.json");
            let modified = fs::metadata(&manifest)?.modified()?;
            let requests: Vec<_> = self.manifest.items.iter().map(|_| Uuid::now_v7()).collect();
            self.manifest.attempt = Some(Attempt {
                owner,
                requests: requests.clone(),
            });
            let temp = self.path.join("items.tmp");
            let file = fs::File::create(&temp)?;
            serde_json::to_writer(&file, &self.manifest)?;
            file.set_modified(modified)?;
            drop(file);
            fs::rename(temp, manifest)?;
            Ok(requests)
        }

        fn message(&self, index: usize, request: Uuid) -> io::Result<Value> {
            let mut message = match &self.manifest.items[index] {
                Original::Text { value } => json!({"text":value}),
                Original::Link { value } => json!({"text":value,"url":value}),
                Original::File { name, mime } => {
                    let file = self.path.join(index.to_string());
                    if fs::metadata(&file)?.len() > 16 << 20 {
                        return Err(io::ErrorKind::InvalidData.into());
                    }
                    json!({"name":name,"mimeType":mime,"content":STANDARD.encode(fs::read(file)?)})
                }
            };
            message["requestId"] = json!(request);
            Ok(message)
        }
    }

    fn next(inbox: &Path, owner: &str) -> io::Result<Option<Draft>> {
        let entries = match fs::read_dir(inbox) {
            Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(None),
            result => result?,
        };
        let mut pending = Vec::new();
        for entry in entries {
            let entry = entry?;
            let Ok(id) = entry.file_name().to_string_lossy().parse::<Uuid>() else {
                continue;
            };
            let path = entry.path();
            let manifest = path.join("items.json");
            match fs::metadata(&manifest) {
                Ok(metadata) => {
                    let modified = metadata.modified()?;
                    if modified.elapsed().unwrap_or_default() < TTL {
                        pending.push((modified, id, path));
                        continue;
                    }
                }
                Err(error) if error.kind() == io::ErrorKind::NotFound => (),
                Err(error) => return Err(error),
            }
            remove(&path)?;
        }
        pending.sort();
        for (_, id, path) in pending {
            let manifest: Manifest = match fs::read(path.join("items.json")) {
                Ok(bytes) => serde_json::from_slice(&bytes)?,
                Err(error) if error.kind() == io::ErrorKind::NotFound => continue,
                Err(error) => return Err(error),
            };
            if manifest
                .attempt
                .as_ref()
                .is_some_and(|attempt| attempt.owner != owner)
            {
                continue;
            }
            if !(1..=24).contains(&manifest.items.len())
                || manifest
                    .attempt
                    .as_ref()
                    .is_some_and(|attempt| attempt.requests.len() != manifest.items.len())
            {
                return Err(io::ErrorKind::InvalidData.into());
            }
            let mut complete = true;
            for (index, item) in manifest.items.iter().enumerate() {
                if matches!(item, Original::File { .. })
                    && !path.join(index.to_string()).try_exists()?
                {
                    complete = false;
                    break;
                }
            }
            if complete {
                return Ok(Some(Draft { id, path, manifest }));
            }
            remove(&path)?;
        }
        Ok(None)
    }

    fn remove(path: &Path) -> io::Result<()> {
        match fs::remove_dir_all(path) {
            Err(error) if error.kind() == io::ErrorKind::NotFound => Ok(()),
            result => result,
        }
    }

    #[cfg(target_os = "ios")]
    fn failure(error: io::Error) -> Value {
        tracing::warn!(kind = ?error.kind(), "lino_share_failed");
        json!({"code":"unavailable"})
    }

    #[cfg(target_os = "ios")]
    fn pending(owner: &str) -> Result<Option<Draft>, Value> {
        use objc2_foundation::{NSFileManager, NSString};
        let group = NSFileManager::defaultManager()
            .containerURLForSecurityApplicationGroupIdentifier(&NSString::from_str(
                "group.io.delino.lino",
            ))
            .and_then(|url| url.to_file_path())
            .ok_or_else(|| failure(io::ErrorKind::NotFound.into()))?;
        next(&group.join("Library/Caches/Inbox"), owner).map_err(failure)
    }

    #[cfg(target_os = "ios")]
    #[tauri::command]
    pub async fn lino_share(
        auth: tauri::State<'_, crate::auth::Auth>,
        session_id: Uuid,
    ) -> Result<Option<Value>, Value> {
        let owner = auth.share_owner(session_id).await?;
        Ok(pending(&owner)?.map(|draft| draft.preview()))
    }

    #[cfg(target_os = "ios")]
    #[tauri::command]
    pub async fn lino_finish_share(
        auth: tauri::State<'_, crate::auth::Auth>,
        session_id: Uuid,
        id: Uuid,
        account: String,
        save: bool,
    ) -> Result<(), Value> {
        static LOCK: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
        let _guard = LOCK.lock().await;
        let owner = auth.share_owner(session_id).await?;
        let mut draft = pending(&owner)?
            .filter(|draft| draft.id == id && owner == account)
            .ok_or_else(|| json!({"code":"not_found"}))?;
        if save {
            let requests = draft.confirm(owner).map_err(failure)?;
            for (index, request) in requests.into_iter().enumerate() {
                let message = draft.message(index, request).map_err(failure)?;
                let response = crate::auth::lino_rpc(
                    auth.clone(),
                    session_id,
                    "/delino.lino.v1.LinoService/SaveMemory".into(),
                    message,
                )
                .await?;
                if !response["memory"]["memoryId"].is_string() {
                    return Err(json!({"code":"unavailable"}));
                }
            }
        }
        remove(&draft.path).map_err(failure)
    }

    #[cfg(all(test, desktop))]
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
            .set_modified(std::time::SystemTime::now() - TTL)
            .unwrap();
        assert!(next(root, "one").unwrap().is_none());
        assert!(!path.exists());
    }

    #[cfg(all(test, desktop))]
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
}
