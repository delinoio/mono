// SPDX-License-Identifier: Apache-2.0

//! Runs an installed coding agent from a Tauri application.
//!
//! The plugin finds the `byoa` command, starts `byoa serve --stdio` for a
//! webview and passes the lines of the protocol without a change. Use it with
//! the npm package `@delino/byoa-tauri`. The owning contract is
//! docs/crates-tauri-plugin-byoa-foundation.md.
//!
//! ```no_run
//! # fn builder<R: tauri::Runtime>(builder: tauri::Builder<R>) -> tauri::Builder<R> {
//! use tauri_plugin_byoa::Policy;
//!
//! builder.plugin(tauri_plugin_byoa::init(|_app| {
//!     // The application reads this directory from its own state.
//!     Policy::new().allow_directory("/home/user/project")
//! }))
//! # }
//! ```

mod connection;
mod find;
mod policy;

use connection::DispatchTask;
pub use connection::{CloseReason, Connections, Event, NotConnected, Owner};
pub use policy::{Agent, Policy};
use tauri::{
    AppHandle, Manager, RunEvent, Runtime, State, Webview, WindowEvent, async_runtime,
    ipc::Channel,
    plugin::{Builder, TauriPlugin},
    webview::PageLoadEvent,
};

type PolicyFn<R> = dyn Fn(&AppHandle<R>) -> Policy + Send + Sync;

struct PolicySource<R: Runtime>(Box<PolicyFn<R>>);

// Keep the plugin's connections behind its event-loop close paths. Public
// Rust Connections can also deliver arbitrary callbacks on worker threads.
#[derive(Default)]
struct PluginConnections(Connections);

impl PluginConnections {
    async fn close_on_main_thread(
        &self,
        webview: String,
        id: u32,
        schedule: impl FnOnce(DispatchTask) -> Result<(), NotConnected>,
    ) -> Result<(), NotConnected> {
        let connections = self.0.clone();
        let (done, mut receipt) = async_runtime::channel(1);
        schedule(Box::new(move || {
            connections.close(&webview, id);
            let _ = done.try_send(());
        }))?;
        receipt.recv().await.ok_or(NotConnected)
    }
}

/// Returns the plugin. `policy` runs for each new connection, so it can return
/// the directory that the user opened last. A change does not affect a
/// connection that is open.
pub fn init<R: Runtime>(
    policy: impl Fn(&AppHandle<R>) -> Policy + Send + Sync + 'static,
) -> TauriPlugin<R> {
    Builder::new("byoa")
        .invoke_handler(tauri::generate_handler![connect, send, close])
        .setup(|app, _api| {
            app.manage(PluginConnections::default());
            app.manage(PolicySource(Box::new(policy)));
            Ok(())
        })
        .on_page_load(|webview, payload| {
            // The scripts of the earlier page cannot close their connections.
            if matches!(payload.event(), PageLoadEvent::Started) {
                let connections = webview.state::<PluginConnections>().0.clone();
                let label = webview.label().to_owned();
                let _ = webview.app_handle().run_on_main_thread(move || {
                    connections.close_webview(&label);
                });
            }
        })
        // RunEvent is delivered by the runtime's main event loop.
        .on_event(|app, event| match event {
            RunEvent::WindowEvent {
                label,
                event: WindowEvent::Destroyed,
                ..
            } => app.state::<PluginConnections>().0.close_window(label),
            RunEvent::Exit => app.state::<PluginConnections>().0.close_all(),
            _ => {}
        })
        .build()
}

// The commands are async, so that they do not run on the main thread.

#[tauri::command]
async fn connect<R: Runtime>(
    app: AppHandle<R>,
    webview: Webview<R>,
    connections: State<'_, PluginConnections>,
    policy: State<'_, PolicySource<R>>,
    events: Channel<Event>,
) -> Result<u32, CloseReason> {
    let owner = Owner {
        webview: webview.label().to_owned(),
        window: webview.window().label().to_owned(),
    };
    let dispatcher = app.clone();
    connections.0.connect_with_delivery(
        owner,
        || (policy.0)(&app),
        move |delivery, event| {
            let events = events.clone();
            delivery.dispatch(
                event,
                |task| {
                    // Check for closure on the main thread at Channel::send,
                    // after the task leaves the event queue.
                    let _ = dispatcher.run_on_main_thread(task);
                },
                move |event| {
                    let _ = events.send(event);
                },
            );
        },
    )
}

#[tauri::command]
async fn send<R: Runtime>(
    webview: Webview<R>,
    connections: State<'_, PluginConnections>,
    connection: u32,
    line: String,
) -> Result<(), NotConnected> {
    connections.0.send(webview.label(), connection, line)
}

#[tauri::command]
async fn close<R: Runtime>(
    webview: Webview<R>,
    connections: State<'_, PluginConnections>,
    connection: u32,
) -> Result<(), NotConnected> {
    connections
        .close_on_main_thread(webview.label().to_owned(), connection, |task| {
            webview
                .app_handle()
                .run_on_main_thread(task)
                .map_err(|_| NotConnected)
        })
        .await
}
