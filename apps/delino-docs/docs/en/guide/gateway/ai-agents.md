# Operate with an AI agent

An AI agent such as Claude Code, Codex or OpenCode can operate the gateway for you. It finds out why requests fail, shows your accounts and costs, changes aliases and helps you connect an account. It never receives a provider key.

This page is about an agent that manages the gateway. To send an agent's model requests through the gateway, [connect the coding agent](/guide/gateway/applications#coding-agents). To limit a single agent execution, use [agent runs](/guide/gateway/agent-runs).

Install the [Delino CLI](/guide/getting-started/downloads) to use MCP with your own installation or [Gateway Cloud](/guide/gateway/cloud).

## Connect the MCP server {#mcp}

`delino mcp` is a local server for the Model Context Protocol (MCP). It uses your [saved login](/guide/gateway/cli#saved-login) and calls the same management actions as the CLI.

Replace old server entries with one `delino` entry. Use `--service gateway`, `--service ownsand`, `--service sandcrew`, `--service sandflow` or `--service sandrun` to restrict access. By default, Gateway is read-only and each Sand service is enabled when an organization is selected.

The client sees two tools. Pass a JavaScript function as `code` to `search` to find operations or to `execute` to call them. Each script runs in a fresh sandbox. Submit changes that need approval separately.

```json
{"name":"search","arguments":{"code":"async () => tools.map(t => t.name)"}}
```

```json
{"name":"execute","arguments":{"code":"async () => call('gateway_overview')"}}
```

1. Save a login. For the agent, use [its own service account](#access) if possible.
2. Preview the change, and then register the server:

   ```bash
   delino mcp install claude-code --dry-run
   delino mcp install claude-code
   ```

   Use `codex` or `opencode` for the other clients. For Gateway Cloud, add `--cloud`.

3. Restart the client. Then ask, for example, "Why do my requests through the gateway fail?"

| Client      | Changed file                        |
| ----------- | ----------------------------------- |
| Claude Code | `~/.claude.json`                    |
| Codex       | `~/.codex/config.toml`              |
| OpenCode 2  | `~/.config/opencode/opencode.jsonc` |

- `mcp install` works on Linux and macOS. It changes only its own entry, keeps a backup and writes no token to the file. To remove the entry, use `--undo`.
- For another client, register the command `delino` with the argument `mcp`. The server uses standard input and output.
- `--url` and `--workspace` select another gateway or workspace. The entry stores these options.

## Choose what the agent can do {#levels}

`--allow` sets the server's level. To change it, run `mcp install` again.

| Level            | The agent can                                                                                                                                  |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `read` (default) | See the state: problems and their causes, accounts, pools, aliases, models, price changes, usage and configuration.                            |
| `configure`      | Also change settings that you can revert: pools, aliases, prices, alert rules, policies and the configuration. It cannot change the providers. |
| `manage`         | Also connect, reconnect and remove accounts, set up a coding agent with a new virtual key, and run the other management actions.               |

Start with `read`. Choose a higher level only when the task needs it.

The level limits only the MCP server, while the login's [permissions](/guide/gateway/access#roles) limit every call. An agent that can run commands as your user can also use your saved login directly.

## Give the agent its own login {#access}

A personal session ends after 12 hours and has all your permissions. For an agent, create a [service account](/guide/gateway/access#service-accounts) with an expiration date and only the permissions it needs:

```bash
expires="$(date -u -d '+90 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "<workspace-id>" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view"],ExpiresAt:$expires}' |
  delino-gateway rpc service.create --input - --json > service.json
```

On macOS, use `date -u -v+90d +%Y-%m-%dT%H:%M:%SZ` for the first line. Then save the token on the agent's computer, under the agent's user account, and delete the file:

```bash
jq -er '.Token' service.json |
  delino-gateway login --token --save --url https://gateway.example.org
```

| Level       | Required permissions                   |
| ----------- | -------------------------------------- |
| `read`      | `view`                                 |
| `configure` | `view`, `manage`, `manage_keys`        |
| `manage`    | `view`, `use`, `manage`, `manage_keys` |

- The saved token replaces your own saved login for the same gateway. If you need both, run the agent under a separate user account on the computer.
- A service account acts for the person who created it. It can use and connect your [own accounts](/guide/gateway/account-pools).
- To revoke access, use `service.revoke`. The virtual keys that the service account issued for itself stop working at the same time.
- For Gateway Cloud, follow [Give a program its own access](/guide/gateway/cloud#service-tokens).

## Approvals {#approvals}

The agent needs your approval before it does any of the following:

- Removes something, such as an account
- Issues a virtual key or grants access
- Replaces a policy, the alert rules or the entire configuration
- Runs a management action that belongs to the `manage` level

If the client can show a dialog, it shows you the change and asks for approval. If it cannot, the agent gets a preview and a confirmation value. The value works once, for 10 minutes and only for that exact change. The agent must show you the preview first.

To change a policy, the agent calls the `set_policy` operation through `execute`, which shows you the new policy and the one it replaces. The general `run_action` operation refuses `policy.set`.

**Warning:** Without a dialog, the gateway cannot check that the agent asked you. Use your client's permission prompts for `execute`.

These tasks always stay with you:

- State that an account is your own and that the provider's terms permit its use through a gateway.
- Sign in, buy a plan and accept terms.
- Decide on higher limits and on requests that cost money.

## How a key stays out of the conversation {#keys}

When an agent connects an account, the key goes from your browser to the gateway. The agent never sees it:

1. The agent selects the service, the name and the pool. A page opens on your computer at a random address on `127.0.0.1`.
2. You create a key at the provider, paste it into the page and confirm the account statement.
3. The gateway encrypts and saves the key. The agent gets only the check result and the next steps.

The page accepts one submission and closes after 10 minutes. It is available only on the computer where the MCP server runs.

- For OpenRouter, the agent can start a sign-in. You then approve a new key instead of copying one.
- When the agent sets up a coding agent, the virtual key goes to a private file. The agent gets only its ID.
- The server refuses input that contains a secret and masks secrets in results.

Do not send a key in the conversation. If you did, delete the key at the provider and create a new one.

## Install the agent skill {#skill}

The skill tells an agent the usual procedures, the rules for secrets and the tasks that need you. It also helps an agent that uses only the CLI. The first command installs it, and the second prints it:

```bash
delino-gateway skill install claude-code
delino-gateway skill
```

Use `--undo` to remove the skill, and `--dry-run` to see the file first. The command does not replace a different skill with the same name.

If the client's skill directory changed after you installed the skill, a new installation stops and shows the old file. First run `skill install` with `--undo`, which removes the old file. Then install the skill again.

## Use another program {#api}

- `delino-gateway actions --json` returns every management action with its permission, its input schema and an example. Another program can call [`action.describe`](/guide/gateway/cli#actions). `Destructive` marks an action that needs a person's approval. The command uses your [saved login](/guide/gateway/cli#saved-login) or `DELINO_GATEWAY_TOKEN`.
- `GET /llms.txt` on the gateway is a short public text for agents. It contains no data about your installation.

## Next steps

- [Pools of your own accounts](/guide/gateway/account-pools) describes the accounts that an agent can connect.
- [Users and access](/guide/gateway/access) describes service accounts and the audit log.
- [Command reference](/guide/gateway/cli) lists all commands.
