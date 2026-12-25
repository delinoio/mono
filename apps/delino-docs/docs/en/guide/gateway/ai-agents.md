# Operate with an AI agent

An AI agent such as Claude Code, Codex or OpenCode can operate the gateway for you. It finds out why requests fail, shows your accounts and costs, changes aliases and helps you to connect an account. It never gets a provider key.

This page is about an agent that manages the gateway. To send the model requests of an agent through the gateway, [connect the coding agent](/guide/gateway/applications#coding-agents). To limit one execution of an agent, use [agent runs](/guide/gateway/agent-runs).

The functions on this page need a version after 0.3.0. They work with your own installation and with [Gateway Cloud](/guide/gateway/cloud).

## Connect the MCP server {#mcp}

`delino-gateway mcp` is a local server for the Model Context Protocol (MCP). It uses your [saved login](/guide/gateway/cli#saved-login), and calls the same management actions as the CLI.

1. Save a login. For the agent, use [its own service account](#access) if possible.
2. Look at the change, and then register the server:

   ```bash
   delino-gateway mcp install claude-code --dry-run
   delino-gateway mcp install claude-code
   ```

   Use `codex` or `opencode` for the other clients. For Gateway Cloud, add `--cloud`.

3. Restart the client. Then ask, for example, "Why do my requests through the gateway fail?"

| Client      | Changed file                        |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` works on Linux and macOS. It changes only its own entry, keeps a backup and writes no token to the file. To remove the entry, use `--undo`. The releases contain only Linux executables, so [build the command from the source](/guide/gateway/installation#build) on macOS.
- For another client, register the command `delino-gateway` with the argument `mcp`. The server uses standard input and output.
- `--url` and `--workspace` select another gateway or workspace. The entry keeps these options.

## Select what the agent can do {#levels}

`--allow` sets the level of the server. To change it, run `mcp install` again.

| Level            | The agent can                                                                                                                                       |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (default) | See the state: problems and their causes, accounts, pools, aliases, models, price changes, usage and configuration.                                 |
| `configure`      | Also change settings that you can change back: pools, aliases, prices, alert rules, policies and the configuration. It cannot change the providers. |
| `manage`         | Also connect, reconnect and remove accounts, set up a coding agent with a new virtual key, and run the other management actions.                    |

Start with `read`. Select a higher level only when the task needs it.

The level limits only the MCP server. The [permissions](/guide/gateway/access#roles) of the login limit every call. An agent that can run commands as your user can also use your saved login directly.

## Give the agent its own login {#access}

A personal session ends after 12 hours and has all your permissions. For an agent, create a [service account](/guide/gateway/access#service-accounts) with an end date and only the necessary permissions:

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

On macOS, use `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` for the first line. Then save the token on the computer and for the user account of the agent, and delete the file:

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Level       | Necessary permissions                  |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- The saved token replaces your own saved login for the same gateway. If you need both, run the agent with a separate user account of the computer.
- A service account works for the person who created it. It can use and connect your [own accounts](/guide/gateway/account-pools).
- To stop the access, use `service.revoke`. The virtual keys that the service account issued for itself stop at the same time.
- For Gateway Cloud, follow [Give a program its own access](/guide/gateway/cloud#service-tokens).

## Approvals {#approvals}

The agent needs your approval before it does one of these things:

- Removes something, for example an account.
- Issues a virtual key or gives access.
- Replaces a policy, the alert rules or the complete configuration.
- Runs a management action that belongs to the level `manage`.

If the client can show a dialog, it shows you the change and asks you. If it cannot, the agent gets a preview and a confirmation value. The value is valid once, for 10 minutes and only for exactly this change. The agent must show you the preview first.

To change a policy, the agent uses the tool `set_policy`, which shows you the new policy and the policy that it replaces. The general tool `run_action` refuses `policy.set`.

**Warning:** Without a dialog, the gateway cannot check that the agent asked you. Use the permission prompts of your client for the tools that change something.

These tasks always stay with you:

- State that an account is your own, and that the terms of the provider permit its use through a gateway.
- Sign in, buy a plan and accept terms.
- Decide about higher limits and about requests that cost money.

## How a key stays out of the conversation {#keys}

When an agent connects an account, the key goes from your browser to the gateway. The agent never sees it:

1. The agent selects the service, the name and the pool. A page opens on your computer. It has a random address on `127.0.0.1`.
2. You create a key at the provider, paste it into the page and confirm the statement about the account.
3. The gateway saves the key encrypted. The agent gets only the result of the check and the next steps.

The page accepts one submission, and closes after 10 minutes. It is available only on the computer where the MCP server runs.

- For OpenRouter, the agent can start a sign-in. Then you approve a new key, and do not copy one.
- When the agent sets up a coding agent, the virtual key goes to a private file. The agent gets only its ID.
- The server refuses an input with a secret, and masks a secret in a result.

Do not send a key in the conversation. If you did, delete the key at the provider, and create a new one.

## Install the agent skill {#skill}

The skill tells an agent the usual procedures, the rules for secrets and the tasks that need you. It also helps an agent that uses only the CLI. The first command installs it, and the second command prints it:

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Use `--undo` to remove the skill, and `--dry-run` to see the file first. The command does not replace another skill with the same name.

If the skill directory of the client changed after the installation, a new installation stops and shows the old file. Run `skill install` with `--undo` first, which removes the old file. Then install the skill again.

## Use another program {#api}

- `delino-gateway actions --json` returns every management action with its permission, its input schema and an example. Another program can call [`action.describe`](/guide/gateway/cli#actions). `Destructive` marks an action that needs the approval of a person. The command uses your [saved login](/guide/gateway/cli#saved-login) or `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` on the gateway is a short public text for agents. It contains no data about your installation.

## Next steps

- [Pools of your own accounts](/guide/gateway/account-pools) describes the accounts that an agent can connect.
- [Users and access](/guide/gateway/access) describes service accounts and the audit log.
- [Command reference](/guide/gateway/cli) lists all commands.
