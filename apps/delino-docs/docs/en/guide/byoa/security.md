# Security and data

This page describes what an agent can do, who can change the policy, what BYOA stores, and what leaves the user's machine.

## An agent works with the permissions of the user

- The working directory is not a sandbox. An agent can read and change any file that the user can, even outside the directory.
- Permission requests depend on the agent. [Each agent takes some actions without a request](/guide/byoa/agents#permissions), and rules in the user's settings can allow more.
- An agent loads the project's configuration from the working directory, for example hooks, instructions and tool servers. Someone else's project can therefore change what the agent does. Open only projects that you trust.
- Automatic approval removes the questions. For Codex, it also removes the Codex sandbox.

If you need to run an agent on content that you do not trust, use a virtual machine, for example an [OwnSand](/guide/ownsand) sandbox.

## The boundary in an application

| Part           | Can do                                                                                                                                        | Cannot do                                                                     |
| -------------- | --------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Rust code      | Select the `byoa` executable, the agent executables and the permitted directories. Enable automatic approval or permanent Codex rule options. | It is trusted. BYOA does not limit it.                                        |
| Web content    | List the agents, log in and out, start runs in permitted directories, answer permission requests, cancel.                                     | Select an executable, its arguments or its environment, or change the policy. |
| Another window | Use its own connection, if it has the permission `byoa:default`.                                                                              | Use the connection of the first window.                                       |

`byoa` checks the policy again for each run. The connection uses only stdin and stdout. BYOA opens no network port.

The web content answers permission requests. Code injected into the web content can select any option that BYOA offers. BYOA offers permanent Codex rule options only if the Rust host calls `allow_codex_persistent_rules()`. An injected script can then approve a command prefix permanently. The saved rule applies to all Codex sessions and projects, including commands with extra arguments. It outlives the run and the application. Protect the web content as you protect your Rust code.

- Do not load remote content in a window with `byoa:default`.
- Set a content security policy.
- Render an agent's text as text. If you render Markdown, do not allow raw HTML.
- Do not let the web content send a path that your Rust code then allows.

## Logins and credentials

- The login runs in the vendor's program. The agent stores its credential in its own location.
- BYOA never reads, stores, returns or logs a token or an API key. No message has a field for a credential.
- A login page and a device code go to the user interface, because the user needs them. Do not log them.
- BYOA uses the login that the agent already has. A logout in your application therefore logs the agent out in all programs.

To replace a credential, log out and log in again with BYOA or with the agent. To replace an API key, change it in the agent's configuration. If you suspect that a credential leaked, revoke it in the vendor account.

## What is stored

| Data                                        | Place                               |
| ------------------------------------------- | ----------------------------------- |
| Credentials, settings and rules of an agent | The agent's directories             |
| Sessions with prompts and answers           | The agent's directories             |
| The selected agent and the session IDs      | Your application, if it stores them |
| Data of BYOA                                | None                                |

To delete a session, use the agent.

## What leaves the machine

- The agent sends prompts, file contents and command output to its model provider. The user's terms and data settings with this vendor apply.
- `byoa` itself makes no network connections. Delino receives no prompts, usage data or error reports.
- The agent can use the network for its own purposes, for example updates, web searches and tool servers.

## Logs

`byoa` writes its log only to stderr. In a Tauri application, the plugin passes the lines to your `tracing` subscriber.

The log contains request IDs, the names of requests and agents, error codes, durations, process IDs, exit codes, agent versions, and the name and version of your application. It does not contain prompts, answers, commands, paths, account names, login pages or credentials.

`byoa` discards the stderr of an agent, because it can contain prompts and paths.

## Check a download

Each release has a `SHA256SUMS` file. The macOS executables are signed and notarized. The Windows executables are not signed, so compare the checksum:

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

The npm packages have provenance information, which you can check with `npm audit signatures`.

## Checklist for a release

- `command_path` selects the `byoa` that you ship.
- The policy allows only directories that the user selected.
- Automatic approval is off, or the user must turn it on and sees a warning.
- If the Rust policy enables permanent Codex rule options, show the full scope of each rule before approval.
- `byoa:default` is only in the capability of windows with your own content.
- The application explains that the agent uses the user's plan.
- The bundle contains the [license files](/guide/byoa/distribution#configure-the-bundle).
- You have read the [vendor terms](/guide/byoa/agents#vendor-terms) of each agent.

## Report a security problem

Do not report a security problem in public. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).
