# Security and data

This page describes what an agent can do, who can change the policy, what BYOA stores, and what leaves the machine of the user.

## An agent works with the permissions of the user

- The working directory is not a sandbox. An agent can read and change each file that the user can, also outside the directory.
- Permission requests depend on the agent. [Each agent does some actions without a request](/guide/byoa/agents#permissions), and rules in the settings of the user can permit more.
- An agent loads the configuration of the project in the working directory, for example hooks, instructions and tool servers. A project of another person can therefore change what the agent does. Open only projects that you trust.
- Automatic approval removes the questions. For Codex, it also removes the sandbox of Codex.

If you must run an agent on content that you do not trust, use a virtual machine, for example an [OwnSand](/guide/ownsand) sandbox.

## The boundary in an application

| Part           | Can do                                                                                                    | Cannot do                                                                     |
| -------------- | --------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Rust code      | Select the `byoa` executable, the agent executables, the permitted directories and automatic approval.    | It is trusted. BYOA does not limit it.                                        |
| Web content    | List the agents, log in and out, start runs in permitted directories, answer permission requests, cancel. | Select an executable, its arguments or its environment, or change the policy. |
| Another window | Use its own connection, when it has the permission `byoa:default`.                                        | Use the connection of the first window.                                       |

`byoa` checks the policy again for each run. The connection uses only stdin and stdout. BYOA opens no network port.

The web content answers the permission requests. Code that an attacker injects into your web content can therefore permit each action. Protect it as you protect your Rust code:

- Load no remote content in a window with `byoa:default`.
- Set a content security policy.
- Render the text of an agent as text. When you render Markdown, do not permit raw HTML.
- Do not let the web content send a path that your Rust code then permits.

## Logins and credentials

- The login runs in the program of the vendor. The agent stores its credential in its own place.
- BYOA never reads, stores, returns or logs a token or an API key. No message has a field for a credential.
- A login page and a device code go to the user interface, because the user needs them. Do not log them.
- BYOA uses the login that the agent already has. A logout in your application is a logout in all programs.

To replace a credential, log out and log in again with BYOA or with the agent. To replace an API key, change it in the configuration of the agent. If you suspect that a credential leaked, revoke it in the account of the vendor.

## What is stored

| Data                                        | Place                                 |
| ------------------------------------------- | ------------------------------------- |
| Credentials, settings and rules of an agent | The directories of the agent          |
| Sessions with prompts and answers           | The directories of the agent          |
| The selected agent and the session IDs      | Your application, when it stores them |
| Data of BYOA                                | None                                  |

To delete a session, use the agent.

## What leaves the machine

- The agent sends prompts, file contents and command output to its model provider. The terms and the data settings of the user with this vendor apply.
- `byoa` itself makes no network connection. Delino gets no prompts, no usage data and no error reports.
- The agent can use the network for its own purposes, for example updates, web searches and tool servers.

## Logs

`byoa` writes its log only to stderr. In a Tauri application, the plugin gives the lines to your `tracing` subscriber.

The log contains the request IDs, the names of the requests and the agents, error codes, durations, process IDs, exit codes, and the name and the version of your application. It does not contain prompts, answers, commands, paths, account names, login pages or credentials.

`byoa` discards the stderr of an agent, because it can contain prompts and paths.

## Check a download

Each release has a `SHA256SUMS` file. The macOS executables are signed and notarized. The Windows executables have no signature, so compare the checksum:

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

The npm packages have provenance information, which you can check with `npm audit signatures`.

## Checklist for a release

- `command_path` selects the `byoa` that you ship.
- The policy permits only directories that the user selected.
- Automatic approval is off, or the user must turn it on and sees a warning.
- `byoa:default` is only in the capability of windows with your own content.
- The application explains that the agent uses the plan of the user.
- The bundle contains the [license files](/guide/byoa/distribution#configure-the-bundle).
- You read the [vendor terms](/guide/byoa/agents#vendor-terms) of each agent.

## Report a security problem

Do not open a public issue. [Send a private report on GitHub](https://github.com/delinoio/mono/security/advisories/new).
