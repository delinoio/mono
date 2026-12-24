// SPDX-License-Identifier: Apache-2.0

//! Tauri plugin of BYOA by Delino.
//!
//! The plugin finds the `byoa` command, starts `byoa serve --stdio` for a
//! webview and passes the protocol lines between them without a change. The
//! Rust code of the application owns the [`Policy`]. The web content cannot
//! change it, and it cannot select the program, its arguments or its
//! environment.
//!
//! ```no_run
//! use tauri_plugin_byoa::{ByoaExt, Policy};
//!
//! tauri::Builder::default()
//!     .plugin(tauri_plugin_byoa::init(Policy::default()))
//!     .setup(|app| {
//!         // For example after the user selected a project directory.
//!         app.byoa()
//!             .set_policy(Policy::default().allow_dir("/home/user/project"));
//!         Ok(())
//!     });
//! ```

mod connection;
mod locate;
mod policy;

use std::{
    collections::HashMap,
    path::PathBuf,
    sync::{
        Arc, Mutex, MutexGuard, PoisonError,
        atomic::{AtomicU32, Ordering},
    },
};

use tauri::{
    Manager, RunEvent, Runtime, Webview, WindowEvent,
    ipc::Channel,
    plugin::{Builder, TauriPlugin},
};

use crate::connection::Connection;
pub use crate::{
    connection::{CloseReason, ConnectError, Event, SendError},
    policy::{Agent, Policy},
};

/// The state of the plugin. Get it with [`ByoaExt::byoa`].
#[derive(Default)]
pub struct Byoa {
    settings: Mutex<Settings>,
    /// The open connection of each webview. A webview that connects again, for
    /// example after a reload, replaces its connection.
    connections: Mutex<HashMap<String, (u32, Arc<Connection>)>>,
    next_id: AtomicU32,
}

#[derive(Default, Clone)]
struct Settings {
    policy: Policy,
    byoa_path: Option<PathBuf>,
}

/// A poisoned lock still holds valid data, because no code here panics while
/// it changes the data.
fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}

impl Byoa {
    /// Replaces the policy. It applies to later connections. An open
    /// connection keeps the policy that it started with.
    pub fn set_policy(&self, policy: Policy) {
        lock(&self.settings).policy = policy;
    }

    /// Selects the `byoa` program. `None` searches for it. When the selected
    /// program does not exist, the plugin does not use another one.
    pub fn set_byoa_path(&self, path: Option<PathBuf>) {
        lock(&self.settings).byoa_path = path;
    }

    /// Closes every connection.
    pub fn disconnect_all(&self) {
        // The temporary guard ends before the connections close.
        let connections = std::mem::take(&mut *lock(&self.connections));
        for (_, connection) in connections.into_values() {
            connection.close();
        }
    }

    fn connect(
        &self,
        webview: &str,
        on_event: impl Fn(Event) + Send + 'static,
    ) -> Result<u32, ConnectError> {
        let settings = lock(&self.settings).clone();
        let program = locate::find(settings.byoa_path.as_deref()).ok_or(ConnectError::NotFound)?;
        let connection = Connection::open(&program, &settings.policy.arguments(), on_event)?;
        let id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let previous = lock(&self.connections).insert(webview.to_owned(), (id, connection));
        if let Some((_, previous)) = previous {
            previous.close();
        }
        Ok(id)
    }

    /// Returns the connection only to the webview that opened it.
    fn connection(&self, webview: &str, id: u32) -> Option<Arc<Connection>> {
        lock(&self.connections)
            .get(webview)
            .filter(|(open, _)| *open == id)
            .map(|(_, connection)| connection.clone())
    }

    fn disconnect(&self, webview: &str, id: Option<u32>) {
        let mut connections = lock(&self.connections);
        if id.is_some() && connections.get(webview).map(|(open, _)| *open) != id {
            return;
        }
        let removed = connections.remove(webview);
        drop(connections);
        if let Some((_, connection)) = removed {
            connection.close();
        }
    }
}

/// Access to the plugin from an application, a window or a webview.
pub trait ByoaExt<R: Runtime> {
    fn byoa(&self) -> &Byoa;
}

impl<R: Runtime, T: Manager<R>> ByoaExt<R> for T {
    fn byoa(&self) -> &Byoa {
        self.state::<Byoa>().inner()
    }
}

// The commands are asynchronous, so that a slow program or a full pipe never
// blocks the main thread of the application.

#[tauri::command(async)]
fn connect<R: Runtime>(webview: Webview<R>, on_event: Channel<Event>) -> Result<u32, ConnectError> {
    webview.byoa().connect(webview.label(), move |event| {
        // An error means that the webview is gone. Its event closes the
        // connection.
        let _ = on_event.send(event);
    })
}

#[tauri::command(async)]
fn send<R: Runtime>(webview: Webview<R>, connection: u32, line: String) -> Result<(), SendError> {
    webview
        .byoa()
        .connection(webview.label(), connection)
        .ok_or(SendError::Closed)?
        .send(&line)
}

#[tauri::command(async)]
fn disconnect<R: Runtime>(webview: Webview<R>, connection: u32) {
    webview.byoa().disconnect(webview.label(), Some(connection));
}

/// Creates the plugin with the first policy. Without a permitted directory, no
/// run can start.
pub fn init<R: Runtime>(policy: Policy) -> TauriPlugin<R> {
    Builder::new("byoa")
        .invoke_handler(tauri::generate_handler![connect, send, disconnect])
        .setup(move |app, _| {
            let byoa = Byoa::default();
            byoa.set_policy(policy);
            app.manage(byoa);
            Ok(())
        })
        .on_event(|app, event| match event {
            RunEvent::WindowEvent {
                label,
                event: WindowEvent::Destroyed,
                ..
            } => {
                // A webview window and its webview have the same label.
                app.byoa().disconnect(label, None)
            }
            RunEvent::Exit => app.byoa().disconnect_all(),
            _ => {}
        })
        .build()
}

#[cfg(all(test, unix))]
mod tests {
    use std::{sync::mpsc, time::Duration};

    use super::*;
    use crate::connection::tests::program;

    #[test]
    fn a_connection_belongs_to_its_webview() {
        let dir = tempfile::tempdir().unwrap();
        let byoa = Byoa::default();
        byoa.set_byoa_path(Some(dir.path().join("missing")));
        assert!(matches!(
            byoa.connect("main", |_| {}),
            Err(ConnectError::NotFound)
        ));
        byoa.set_byoa_path(Some(program(dir.path(), "echo")));

        let (events, received) = mpsc::channel();
        let first = byoa
            .connect("main", move |event| {
                if matches!(event, Event::Closed { .. }) {
                    events.send(event).unwrap();
                }
            })
            .unwrap();
        assert!(byoa.connection("other", first).is_none());
        // A reload opens a new connection, and the earlier program ends.
        let second = byoa.connect("main", |_| {}).unwrap();
        assert_eq!(
            received.recv_timeout(Duration::from_secs(10)).unwrap(),
            Event::Closed {
                reason: CloseReason::Closed
            }
        );
        assert!(byoa.connection("main", first).is_none());
        // A late request of the earlier page does not close the new connection.
        byoa.disconnect("main", Some(first));
        assert!(byoa.connection("main", second).is_some());
        let third = byoa.connect("settings", |_| {}).unwrap();
        byoa.disconnect("main", None);
        assert!(byoa.connection("main", second).is_none());
        assert!(byoa.connection("settings", third).is_some());
        byoa.disconnect_all();
        assert!(byoa.connection("settings", third).is_none());
    }
}
