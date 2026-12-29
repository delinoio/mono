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

use connection::{ChannelHandoff, Delivery};
pub use connection::{CloseReason, Connections, Event, NotConnected, Owner};
pub use policy::{Agent, Policy};
use tauri::{
    AppHandle, Manager, RunEvent, Runtime, State, Webview, WindowEvent,
    ipc::{Channel, InvokeResponseBody, IpcResponse},
    plugin::{Builder, TauriPlugin},
    webview::PageLoadEvent,
};

type PolicyFn<R> = dyn Fn(&AppHandle<R>) -> Policy + Send + Sync;

struct PolicySource<R: Runtime>(Box<PolicyFn<R>>);

struct ChannelEvent {
    body: InvokeResponseBody,
    handoff: Option<ChannelHandoff>,
}

impl IpcResponse for ChannelEvent {
    fn body(self) -> tauri::Result<InvokeResponseBody> {
        // The pinned Tauri version calls body inside Channel::send before it
        // invokes the app interceptor or forwards the message. Release the
        // handoff here so an interceptor can request or wait for closure.
        drop(self.handoff);
        Ok(self.body)
    }
}

fn send_channel_event(
    channel: &Channel<ChannelEvent>,
    delivery: &Delivery,
    event: Event,
) -> tauri::Result<()> {
    let terminal = matches!(event, Event::Closed { .. });
    // Serialize before admission so close never waits on payload size.
    let body = event.body()?;
    let handoff = if terminal {
        None
    } else {
        let Some(handoff) = delivery.begin_channel_send() else {
            return Ok(());
        };
        Some(handoff)
    };
    channel.send(ChannelEvent { body, handoff })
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
            app.manage(Connections::default());
            app.manage(PolicySource(Box::new(policy)));
            Ok(())
        })
        .on_page_load(|webview, payload| {
            // The scripts of the earlier page cannot close their connections.
            if matches!(payload.event(), PageLoadEvent::Started) {
                webview
                    .state::<Connections>()
                    .close_webview(webview.label());
            }
        })
        .on_event(|app, event| match event {
            RunEvent::WindowEvent {
                label,
                event: WindowEvent::Destroyed,
                ..
            } => app.state::<Connections>().close_window(label),
            RunEvent::Exit => app.state::<Connections>().close_all(),
            _ => {}
        })
        .build()
}

// The commands are async, so that they do not run on the main thread.

#[tauri::command]
async fn connect<R: Runtime>(
    app: AppHandle<R>,
    webview: Webview<R>,
    connections: State<'_, Connections>,
    policy: State<'_, PolicySource<R>>,
    events: Channel<ChannelEvent>,
) -> Result<u32, CloseReason> {
    let owner = Owner {
        webview: webview.label().to_owned(),
        window: webview.window().label().to_owned(),
    };
    connections.connect_with_delivery(
        owner,
        || (policy.0)(&app),
        move |delivery, event| {
            let _ = send_channel_event(&events, delivery, event);
        },
    )
}

#[tauri::command]
async fn send<R: Runtime>(
    webview: Webview<R>,
    connections: State<'_, Connections>,
    connection: u32,
    line: String,
) -> Result<(), NotConnected> {
    connections.send(webview.label(), connection, line)
}

#[tauri::command]
async fn close<R: Runtime>(
    webview: Webview<R>,
    connections: State<'_, Connections>,
    connection: u32,
) -> Result<(), NotConnected> {
    connections.close(webview.label(), connection);
    Ok(())
}
