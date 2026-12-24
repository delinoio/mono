# Project: byoa

## Goal

BYOA ("Bring Your Own Agent") lets an application run the coding agent that its user already has, with the user's own login and subscription. An application developer adds a UI package and a Tauri plugin. The user installs the `byoa` command and an agent such as OpenAI Codex.

Problem: each application that runs a coding agent must find the installation, start the login of the vendor, control the agent process, convert the vendor events and show the permission requests. BYOA does this work once, for desktop applications, the terminal and other Go programs.

BYOA is not an agent harness. It has no agent loop, no tools and no model calls. It does not include a complete chat UI.

The first version supports OpenAI Codex, Grok Build and OpenCode in Tauri desktop applications: installation check, login, run, permission requests and cancellation. It also contains a driver for Claude Code, which is [off by default](#agents).

## Project ID

`byoa`

In public text, use the name "BYOA by Delino". Another open source project also uses the name BYOA ([plannotator/byoa](https://github.com/plannotator/byoa)).

## Domain Ownership Map

A `planned` path changes to an actual path in the change that creates it.

- `protos/delino/byoa/`: the protocol schemas in `v1/`, the committed Go bindings and the npm package `@delino/byoa-protocol`.
- `oss/byoa/`: the Go command and the public Go packages, the npm package `@delino/byoa-tauri` in `packages/tauri/` and the Rust crate `tauri-plugin-byoa` in `crates/tauri-plugin-byoa/`. It will also have the npm package `@delino/byoa-react` and the distribution tools (`planned`).

| Component ID    | Artifact                | Kind        | Responsibility                                                                         | Status  |
| --------------- | ----------------------- | ----------- | -------------------------------------------------------------------------------------- | ------- |
| `byoa-protocol` | `@delino/byoa-protocol` | npm package | Message types and the `Transport` interface                                            | Draft   |
| `byoa-command`  | `byoa`                  | Go command  | Find, log in to and run the agents; `login`, `status`, `run` and `serve --stdio`       | Draft   |
| `byoa-tauri`    | `@delino/byoa-tauri`    | npm package | `Transport` through the Tauri plugin                                                   | Draft   |
| `byoa-tauri-rs` | `tauri-plugin-byoa`     | Rust crate  | Find, start and stop the `byoa` command, and pass its messages between Rust and the UI | Draft   |
| `byoa-react`    | `@delino/byoa-react`    | npm package | Hooks, unstyled components and optional default styles                                 | Planned |

All components use Apache-2.0.

## Domain Contract Documents

- [protos-byoa-contract.md](protos-byoa-contract.md): the protocol between a client and `byoa serve --stdio`.
- [cmds-byoa-foundation.md](cmds-byoa-foundation.md): the `byoa` command, the public Go packages and the drivers.
- [crates-byoa-tauri-foundation.md](crates-byoa-tauri-foundation.md): the Tauri plugin and the npm package `@delino/byoa-tauri`.

The change that adds the first runtime code of the React package also adds its domain contract. Until then, the invariants below record the decisions.

## Cross-Domain Invariants

### Package boundaries

```
@delino/byoa-tauri ──▶ @delino/byoa-protocol ◀── @delino/byoa-react
```

- `@delino/byoa-tauri` and `@delino/byoa-react` never import each other. The application creates a `Transport` and gives it to the React provider.
- `@delino/byoa-protocol` depends only on `@bufbuild/protobuf`.
- `@delino/byoa-react` has React as a peer dependency. It does not depend on `delino-ui`, `@ui-sdk/core`, `@ui-sdk/react` or Tauri.
- The three npm packages have the same version and are released together. The `byoa` command has its own version. The [protocol version](protos-byoa-contract.md#versions) decides whether they work together.
- The Go code that runs an agent is a public Go package, so that the [SandCrew bridge](cmds-sandcrew-bridge-foundation.md) can use it later. It must not import code from `servers/` or `cmds/`.

### Installation

- The user installs `byoa` and the agents. BYOA packages and applications never download or install them. The UI shows the installation command for the operating system, a copy control and a control to check again.
- A desktop application on macOS does not get the `PATH` of the user's shell. The plugin searches in this order: the path that the user selected, `PATH`, and the known installation directories. `byoa` uses the same order for the agents.
- The UI separates these states, because each needs a different user action: `byoa` is missing, `byoa` is incompatible, the agent is missing, the agent is incompatible, the user is logged out, a login is in progress, and the agent is ready. The first two come from the plugin. The others come from the protocol.

### Login and credentials

- The login always runs in the program of the vendor. The agent stores its own credentials. BYOA never reads, stores, returns or logs a token.
- `byoa` uses the existing login of the agent. It does not create a separate profile.
- BYOA has no API key input in the first version. An agent that the user configured with an API key still works, and `AccountKind` shows it.

### Agents

- `byoa` has one driver for each agent and converts the vendor events to the protocol events. A client never gets a vendor message.
- Three driver kinds cover the agents:

| Agent        | Installed command | Driver kind                                                     | Login in the UI      | Default |
| ------------ | ----------------- | --------------------------------------------------------------- | -------------------- | ------- |
| OpenAI Codex | `codex`           | `codex app-server`                                              | Browser, device code | On      |
| Grok Build   | `grok`            | [Agent Client Protocol](https://agentclientprotocol.com/) (ACP) | Browser              | On      |
| OpenCode     | `opencode`        | ACP                                                             | None                 | On      |
| Claude Code  | `claude`          | `claude --print` with JSON messages                             | None                 | Off     |

- When the UI has no login, the user logs in with the command of the agent in a terminal, for example `opencode auth login`.
- ACP: the driver uses only agents that have an ACP server in their own command. It never starts an ACP adapter, because the adapters need Node.js.
- Cursor: the Cursor CLI [is now part of Grok Build](https://docs.grok.com/build/whats-new), so BYOA has no separate Cursor driver.
- Claude Code: the driver is off until Anthropic confirms that the BYOA use is permitted. Anthropic [does not permit](https://code.claude.com/docs/en/legal-and-compliance) third-party developers to offer Claude.ai login in their applications or to route requests through the plan credentials of their users. It permits a user to log in to the unmodified Claude Code program. The host application can turn the driver on with `--enable-agent claude-code`. The driver never offers a login or a logout.
- `byoa` always runs an agent in the mode in which it asks for permission. A permission rule or hook that the user configured in the agent still applies, so the agent does not ask for an action that such a rule allows.

### Process and security boundary

- The Tauri application starts `byoa serve --stdio` as a child process. BYOA opens no network port.
- The web content of the application is less trusted than its Rust code. The web content cannot select the executable, its arguments or its environment.
- The Rust code sets the policy of the process with command arguments: `--allow-dir <path>` for each permitted directory tree, `--allow-auto-approve` and `--enable-agent <agent>` for each agent that is off by default. `byoa` enforces this policy for every run. No protocol message can change it.
- `--allow-dir` limits where a run can start. It is not a sandbox: the agent can access what the permissions of the user and the agent allow.
- When stdin closes, `byoa` cancels its runs and logins, stops the agent processes that it started and exits. This also covers a crash of the application.
- Mobile applications cannot start `byoa`. They need a `Transport` to a remote service, which is not in this project.

### React package

The package has three layers, and an application can use any of them:

1. Hooks: `useAgents()`, `useLogin()` and `useRun()` give state and actions with plain TypeScript values.
2. Unstyled components, for example `Agent.Root`, `Agent.Status`, `Login.Trigger`, `Login.DeviceCode`, `Setup.InstallGuide`, `Run.Output`, `Run.Permission` and `Run.Cancel`. Each element accepts `className` and `render` and has a `data-state` attribute. The components own the behavior and the accessibility.
3. Default styles in the optional file `@delino/byoa-react/styles.css`, with CSS variables.

- The package has no dialog, select or toast. The application puts the components in its own dialog.
- The default text is English. The `messages` property of the provider replaces it.
- The UI selects its text from enum values such as `ErrorCode`, not from diagnostic messages.

### Relation to SandCrew

This project does not change SandCrew. The [SandCrew contracts](project-sandcrew.md) own its credential storage, its bridge and its event schema. Use of the BYOA Go packages, components or schemas in SandCrew needs a change of those contracts.

### Open decisions

- Support for Tauri 2. The first version of `tauri-plugin-byoa` supports the Tauri 3 alpha version that `delidev` uses. If another application uses Tauri 2, a shared Rust crate and one plugin for each major version are necessary.
- The distribution channels of the `byoa` command.
- The confirmation from Anthropic that BYOA can run Claude Code with the plan of the user.
- The npm release workflow. The repository does not publish npm packages yet, so `@delino/byoa-protocol` stays private until that workflow exists.

## Change Policy

- Update the [protocol contract](protos-byoa-contract.md) and the schemas in the same change.
- Update this index when a component, a package boundary, the security boundary or an open decision changes.
- Add the domain contract of a component before or together with its first runtime code.

## References

- [Repository defaults](repository-defaults.md)
- [License contract](repository-license-contract.md)
- [Project index template](project-template.md)
- [SandCrew project](project-sandcrew.md)
- [DeliDev project](project-delidev.md)
- [Codex app-server](https://learn.chatgpt.com/docs/app-server)
