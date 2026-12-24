# BYOA by Delino

BYOA ("Bring Your Own Agent") runs the coding agents that you already installed, with your own login and subscription. It is for application developers who want to add a coding agent to their application, and it also works in a terminal.

BYOA is not an agent. It has no agent loop, no tools and no model calls. It finds the installed agent, starts it, asks you for permission and reports what the agent does in one format for all agents.

BYOA has no release yet. Build it from this repository:

```sh
go build -o byoa ./oss/byoa/cmd/byoa
```

## Use it in a terminal

```sh
byoa status
byoa login <agent>
byoa run <agent> --dir ./project "Explain this project"
```

`byoa run` prints each permission request with its options. Type the number of your answer. `--auto-approve` allows every request, so use it only in a directory that you can lose.

## Use it in an application

In a Tauri 3 application, register the plugin with the directories where an agent can work:

```rust
tauri::Builder::default()
    .plugin(tauri_plugin_byoa::init(
        tauri_plugin_byoa::Policy::default().allow_dir("/path/to/project"),
    ))
```

Add the permission `byoa:default` to the capability of the window. In the window, `createTauriTransport()` of `@delino/byoa-tauri` opens the connection.

In another program, start `byoa serve --stdio --allow-dir <path>` as a child process and exchange one JSON message on each line. The [protocol contract](../../docs/protos-byoa-contract.md) describes the messages.

## Your credentials

The login always runs in the program of the vendor, and that program stores its own credentials. BYOA never reads, stores or logs a token.

## License

[Apache-2.0](LICENSE)
