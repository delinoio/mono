# crates-byoa-tauri foundation contract

## Scope

This contract owns the Tauri integration of [`byoa`](project-byoa.md):

- `oss/byoa/crates/tauri-plugin-byoa/`: the Rust crate `tauri-plugin-byoa`, component `byoa-tauri-rs`.
- `oss/byoa/packages/tauri/`: the npm package `@delino/byoa-tauri`, component `byoa-tauri`.

## Runtime and Language

Rust for the plugin and TypeScript for the package. The plugin supports Tauri 3 on Linux, macOS and Windows. The versions of the Tauri crates are pinned, because Tauri 3 is in alpha. The plugin uses no webview runtime itself.

## Users and Operators

Developers of Tauri applications.

## Interfaces and Contracts

### Rust

- `init(policy)` creates the plugin `byoa`.
- `Policy` holds the permitted directories, the permission for automatic approval and the agents that are off by default. The default permits no run.
- `app.byoa()` of the trait `ByoaExt` changes the settings: `set_policy`, `set_byoa_path` and `disconnect_all`. A new policy applies to later connections. To apply it at once, close the connections, and the web content connects again.

### Commands and permissions

The web content uses three commands. The permission set `byoa:default` permits all of them.

| Command      | Parameters                 | Result                                                      |
| ------------ | -------------------------- | ----------------------------------------------------------- |
| `connect`    | `onEvent`: a Tauri channel | The connection ID, or the error `notFound` or `startFailed` |
| `send`       | `connection`, `line`       | None, or the error `closed` or `invalidLine`                |
| `disconnect` | `connection`               | None                                                        |

The events are `{"type":"message","line":...}` with one `ServerMessage`, and `{"type":"closed","reason":...}` with the reason `closed` or `exited`. `closed` is the last event.

### Connections

- One connection is one process `byoa serve --stdio`. The plugin passes the lines without a change.
- Each webview has at most one connection. A second `connect` of a webview, for example after a reload, closes the first one. Only the webview that opened a connection can use it.
- The plugin closes the connections when the window or the application ends.
- To close a connection, the plugin closes the stdin of `byoa`. It kills `byoa` when it does not exit in 10 seconds.
- The commands run outside the main thread, so a slow program does not block the application.

### Search

The plugin uses the path of `set_byoa_path`, or the first `byoa` program in `PATH` and in the common installation directories. It ignores relative directories in `PATH`. When the selected path is not a program, the plugin does not use another one.

### TypeScript

`createTauriTransport()` returns a [`Transport`](protos-byoa-contract.md#typescript-package). `connect` rejects with the reason `command-missing` for `notFound` and with `start-failed` for every other error.

## Storage

The plugin and the package store nothing. The application stores a path that the user selected.

## Security

- The [security boundary](project-byoa.md#process-and-security-boundary) applies: the web content selects no program, no argument, no environment and no policy.
- `send` accepts one line of at most 4 MiB.
- An application gives `byoa:default` only to windows that show its own content.

## Logging

The plugin writes `tracing` events for the start and the stop of `byoa` with the process ID and the exit code. It forwards the log lines of `byoa` with the target `byoa`. It never logs a protocol line.

## Build and Test

- `cargo test -p tauri-plugin-byoa` and `cargo clippy -p tauri-plugin-byoa --all-targets -- -D warnings`. The process tests run on Linux and macOS.
- `pnpm exec turbo run build typecheck test --filter=@delino/byoa-tauri`.
- No automated test starts a Tauri application. After a change of a command, an event or a permission, check a run with permission request in an application, and record the result in the pull request.

## Dependencies and Integrations

- The [`byoa` command](cmds-byoa-foundation.md), which the user installs.
- `@delino/byoa-protocol`, and `@tauri-apps/api` as a peer dependency.

## Change Triggers

- Update this contract when a command, an event, the policy or the search changes.
- Update the [project index](project-byoa.md) when the supported Tauri versions or the security boundary change.

## References

- [project-byoa.md](project-byoa.md)
- [protos-byoa-contract.md](protos-byoa-contract.md)
- [Repository defaults](repository-defaults.md)
- [Tauri plugin development](https://v3.tauri.app/develop/plugins/)
