# Agent sessions

SandRun runs cloud sessions of coding agents on your devices. The agent service of the vendor still controls the session and calls the model. The commands, the file changes and the repository are in a sandbox on your device.

SandRun supports Claude Code, Cursor and Devin on Linux and macOS guests. OpenAI Codex is not available: the console lists it, but you cannot save a runner profile for it.

To let an agent on your own computer use another system, you do not need this page. Use the [MCP server](/guide/sandrun/mcp).

## Requirements of each vendor

| Item                    | Claude Code                                                                                         | Cursor                                                                    | Devin                                                     |
| ----------------------- | --------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- | --------------------------------------------------------- |
| Vendor feature          | [Self-hosted environments](https://code.claude.com/docs/en/self-hosted-environments), a public beta | [Self-hosted pools](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview) |
| Vendor plan             | Team or Enterprise                                                                                  | Enterprise                                                                | Pro, Max or Teams                                         |
| Vendor role             | Owner                                                                                               | Team admin                                                                | Account admin, or a role with Outposts write              |
| Credentials for SandRun | Environment key                                                                                     | Service account API key                                                   | API token and outpost token                               |
| Setting in SandRun      | —                                                                                                   | Name of the pool                                                          | Name of the outpost                                       |
| Program in the runner   | `claude`                                                                                            | `agent`                                                                   | `devin`                                                   |

Vendor plans and prices can change. Check the documentation of the vendor.

## How a session runs

1. A user starts a session at the vendor, and selects your environment, pool or outpost.
2. The vendor tells SandRun that a session waits. SandRun creates a request for the runner profile of the integration.
3. SandRun creates a sandbox, installs the agent program if it is missing, and starts it for this one session.
4. The agent works until the session ends or stays idle. Then the program exits, the request changes to **Ended** with **Completed**, and SandRun deletes the sandbox.

**Warning:** Everything in the sandbox is lost when the session ends. Tell the agent to push its work before the session ends. If a user continues an old session, it gets a new sandbox.

## Set up an integration

The steps are the same for each vendor. First prepare the vendor as the sections below explain.

1. In the [SandRun console](https://sandrun.delino.io), open **Integrations** and select **Create agent integration**.
2. Select the **Vendor**, enter a **Name**, and enter the credentials and settings. Select **Create integration**.
3. Open **Runner profiles** and select **Create runner profile**. Set **Workload kind** to **Agent session**, and select the integration in **Agent integration**. Use an image with the [tools for this vendor](/guide/sandrun/images).
4. Start a session at the vendor. The **Requests** page shows a request of the kind **Agent session**.

SandRun accepts sessions only while the integration has a runner profile and the OwnSand link is **Active**. If an integration has more than one profile, all sessions go to the oldest profile. To use different sizes or systems, create one environment, pool or outpost for each, with one integration for each.

## Claude Code

Prepare Claude Code:

1. An owner of the Claude organization opens the [Cloud environments page](https://claude.ai/admin-settings/cloud-environments) and turns on **Allow self-hosted environments**.
2. Under **Self-hosted environments**, select **New** and enter a name.
3. Select **Copy environment key**. Claude shows the key once. The key expires 365 days after its creation.

In SandRun, create an integration with the vendor Claude Code and the **Environment key**.

To start a session, open [claude.ai/code](https://claude.ai/code) and select your environment. Sessions from the mobile and desktop apps, from scheduled tasks and from `claude --cloud` also work.

**Repositories.** The runner clones the repository over HTTPS. SandRun gives the runner no Git credential. Public repositories work without more setup. For a private repository, or to push, the image must supply a credential that works without a prompt, for example a credential helper. The image must also have a Git identity:

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**Limits.**

- Windows guests are not supported by Claude Code.
- A session request is valid for 15 minutes. If no runner is ready in this time, the request ends with **Expired**, and Claude Code sends a new one. Set a **Warm count** or a high priority if this occurs frequently.
- After 30 minutes without activity, the runner ends. The next message of the user starts a new runner.
- The runner stops 5 minutes before the **Maximum TTL** of the profile, so that the session can continue in a new runner.

## Cursor

The documentation of Cursor also uses the name Grok Build for this product.

Prepare Cursor:

1. A team admin opens the settings for self-hosted machines in the Cloud Agents dashboard, and turns on **Enable self-hosted machines**.
2. Create a [service account](https://cursor.com/docs/account/enterprise/service-accounts) and an API key for it. The key needs permission to run cloud agents. User and personal keys do not work.
3. Select a name for the pool, for example `sandrun-linux`. Use a pool without a repository, which Cursor calls an any-repo pool. If the pool does not exist yet, the first worker creates it. To register it before, use the Cloud Agents API.

In SandRun, create an integration with the vendor Cursor, the **Service account API key** and the **Cursor self-hosted pool name**.

SandRun keeps the API key. It gives each worker a session token that works only for the session of that worker. If you install the Cursor CLI in the image yourself, use a version that supports the `--auth-token-file` option.

To start a session, select the pool in the Cloud Agents web app. In Slack, add `pool=<pool-name>` to the message for the agent. If an admin restricted the pool to a list of users, add the service account of SandRun to this list.

**Repositories.** The agent starts in the home directory, without a repository. SandRun does not turn on the automatic clone of Cursor. The agent must clone the repository itself, so the image must supply a Git credential for private repositories. You can put a Cursor rule with the clone instructions in `~/.cursor/rules` in the image.

**Limits.**

- After a session ends, the worker waits 10 minutes for the next message, and then ends.
- One Cursor service account can watch at most 4 pools. Use another service account for more integrations.
- When SandRun ends a waiting request, for example at the maximum queue wait, the user sees an error message in the Cursor session.

## Devin

Prepare Devin:

1. In the [Devin app](https://app.devin.ai), open **Settings**, **Environment** and **Outposts**, and select **Create Outpost**. Enter a name, and select the platform of your runner profile: Linux or macOS.
2. Copy the outpost token. Devin shows it once.
3. Create a service user with the permission **Outposts write**, and an API token for it. SandRun uses this token to receive the sessions.

In SandRun, create an integration with the vendor Devin, the **API token**, the **Outpost token** and the **Devin outpost name**.

To start a session, open **Configuration** and then **Virtual environment** in a new session, and select the outpost. In Slack, use `!outpost <name>`. The outpost must be a shared outpost.

**Repositories.** Devin uses the directory `repos` in the home directory and clones missing repositories. Clone large repositories to `/root/repos` in a Linux image, or to `/var/root/repos` in a macOS image, to make the start faster. For private repositories, the image must supply the Git credential.

**Limits.**

- The platform of the outpost must be the same as the guest system of the profile.
- SandRun connects to `api.devin.ai`. It does not support a dedicated Devin deployment with another address.
- Browser features need Chrome or Chromium in the image, and screen recordings need `ffmpeg`.

## Change or delete an integration

To replace a credential, open **Integrations** and select **Edit**. An empty field keeps the saved value. After the replacement, SandRun connects to the vendor again with the new value. Runners that already started keep the old credential until they end.

You can delete an integration only when no runner profile uses it. Delete the profile first. If SandRun still holds a session of the vendor, the deletion fails. Try again after the sessions end. After the deletion, revoke the credentials at the vendor.

## Security

The agent and all code that it runs are in the sandbox. They can read the credential that SandRun gives to the runner:

| Vendor      | Credential in the sandbox         | Credential that stays in SandRun |
| ----------- | --------------------------------- | -------------------------------- |
| Claude Code | A credential for this one session | Environment key                  |
| Cursor      | A credential for this one session | The service account API key      |
| Devin       | The outpost token                 | API token                        |

**Warning:** For Devin, code in a session can read a credential that connects workers to your outpost. Use a separate outpost for SandRun, with the smallest possible permissions.

A session also has access to the internet and to everything in the image.

## Next steps

- [Runner images](/guide/sandrun/images)
- [Runner profiles](/guide/sandrun/profiles)
- [Security and data](/guide/sandrun/security)
