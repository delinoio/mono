# crates-tauri-plugin-byoa foundation

## Scope

This contract owns the Tauri integration of [`byoa`](project-byoa.md) (Apache-2.0):

- `byoa-tauri-rs`: the Rust crate `tauri-plugin-byoa` at `crates/tauri-plugin-byoa/`.
- `byoa-tauri`: the npm package `@delino/byoa-tauri` at `packages/byoa-tauri/`.

The two parts are one interface between Rust and the web content, so they change together.

## Runtime and Language

- Rust for desktop targets. The crate is a member of the root Cargo workspace.
- TypeScript for the package. It runs in the webview.
- The crate supports Tauri 3. The versions are exact, because the alpha versions of Tauri 3 can change their API. `delidev` uses the same versions.

## Users and Operators

- Developers of Tauri desktop applications.
- `@delino/byoa-react`, which gets the `Transport` from the application.

## Interfaces and Contracts

### Rust

```rust
tauri::Builder::default().plugin(tauri_plugin_byoa::init(|app| {
    Policy::new().allow_directory(project_directory(app))
}))
```

- `init` gets a function that returns the `Policy` of a new connection. The function runs for each connection, so the application can return the directory that the user opened last. A changed policy does not affect an open connection. The application closes the connection and connects again.
- `Policy::new()` permits no run. `allow_directory`, `allow_auto_approve`, `command_path` and `agent_path` extend it. They become the [arguments of `byoa serve`](cmds-byoa-foundation.md#commands).
- The [application developer installs `byoa` and the agents](project-byoa.md#installation). `command_path` selects the installed `byoa`, and `agent_path` selects the executable of an agent.
- The search for `byoa` has this order: `command_path`, `PATH`, and the known installation directories. A selected path has no fallback. A relative `PATH` entry is ignored.
- Each connection has its own `byoa` process and belongs to the webview that opened it. Another webview cannot use it.
- A connection closes when its webview loads another page, when its window is destroyed and when the application exits. This also applies while the connection opens. The plugin closes the stdin of `byoa`, which then [stops the agents](protos-byoa-contract.md#agent-processes). After 30 seconds the plugin kills `byoa`. After an application exit, the plugin cannot do that, and the [limit of `byoa serve` itself](cmds-byoa-foundation.md#slow-and-lost-clients) applies.
- Closing a child webview with an open connection via `Webview::close` while its window stays open is unsupported. Applications must close the connection before closing the child separately. Closing the child sends no event to the plugin, so the `byoa` process and its runs can continue until the original window is destroyed, the application exits or a new webview with the same label starts loading a page.
- Reparenting a connected child webview via `Webview::reparent` is unsupported. Applications must close the connection before moving the child. Reparenting sends no event to the plugin. The connection stays bound to the window recorded at `connect`. Destroying the original window closes the connection. Destroying the new window leaves it open.
- The plugin has the commands `connect`, `send` and `close`. The permission set `byoa:default` permits them.
- While a connection is open, the plugin forwards output lines unchanged and in order. If `byoa` exits unexpectedly, the plugin forwards the remaining output lines it reads before reporting `UnexpectedExit` in the final `Closed` event.
- The `close` command and the handlers for page load, window destruction and application exit request closure without waiting for output callbacks. Once a close request marks a connection as closing, no new line is admitted. A line admitted before the request can finish. The plugin continues to drain process output and sends one final `Closed` event with the reason `Closed` after any admitted line callback or channel send finishes.
- Rust `Connections` admits each line immediately before invoking its callback. The Tauri plugin sends from the process supervisor thread. A close request can wait for an admitted send to enter Tauri's response body resolver. The plugin releases this handoff before Tauri invokes the application interceptor. An admitted send can finish and its line can reach the webview after the close request returns.
- The plugin rejects a line sent through `send` if it contains a line feed or a carriage return, because it would become two messages.

### TypeScript

- `createTauriTransport()` returns a [`Transport`](protos-byoa-contract.md#typescript-package).
- `connect` rejects with `CommandNotFound` when the plugin does not find `byoa`, and with `StartFailed` for each other failure, for example a missing plugin or permission.
- After `close()`, the transport reports `Closed` at once and ignores later messages. The process can need some seconds to end.
- A `send` that is pending or queued when the connection ends rejects with the reason that ended the connection if the plugin rejects it: `Closed` after `close()`, and `UnexpectedExit` after an unexpected exit. A rejection while the connection is open has the reason `UnexpectedExit`. A `send` that starts after the end rejects with `Closed`.
- `@tauri-apps/api` is a peer dependency. The package accepts the version that `delidev` uses and the version that the last `byoa` release needs, so that applications on that release can install it. It uses only `@tauri-apps/api/core`, which is the same in both versions. The package does not import React or `@delino/byoa-react`.

## Storage

None.

## Security

- The web content is less trusted than the Rust code. It cannot select the executable, its arguments, its environment or the policy. No command has a parameter for them.
- The web content can start runs in the permitted directories and answer permission requests. An application must not give the permission `byoa:default` to a window with remote content.
- `byoa` checks the policy again for every run.

## Logging

The crate uses `tracing`: `byoa_command_not_found`, `byoa_start_failed`, `byoa_started`, `byoa_ended` (with the reason and the exit code) and `byoa_killed`. It forwards each log line of `byoa` at the level `info`. A line that is not valid UTF-8 does not end this: the plugin replaces the invalid bytes with U+FFFD. It never logs a protocol message. The package logs `byoa_message_invalid` with the length of the line.

## Build and Test

- `cargo test -p tauri-plugin-byoa` checks the arguments, the search and the connections. The connection test starts its own binary as a fake `byoa`.
- `pnpm exec turbo run build typecheck test --filter=@delino/byoa-tauri` checks the package with the mocks of the Tauri API.
- CI runs both in the existing Rust and workspace jobs.
- Before a Tauri update, check the plugin in an application with the real `byoa`: connect, a page reload, a closed window and an application exit. CI does not start an application.

## Dependencies and Integrations

- `tauri` and `tauri-plugin` 3 alpha, `serde` and `tracing`.
- `@delino/byoa-protocol`, `@bufbuild/protobuf` and `@tauri-apps/api`.
- The [`byoa` command](cmds-byoa-foundation.md).

## Change Triggers

- Update the [command contract](cmds-byoa-foundation.md) when an argument of `byoa serve` changes.
- Update the [project index](project-byoa.md) when the supported Tauri versions or the security boundary change.

## References

- [project-byoa.md](project-byoa.md)
- [protos-byoa-contract.md](protos-byoa-contract.md)
- [Repository defaults](repository-defaults.md)
- [Domain contract template](domain-template.md)
