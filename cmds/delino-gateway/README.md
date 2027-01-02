# Delino Gateway command reference · v1

Run `delino-gateway help` for the command list and `delino-gateway version` for the installed version. If you add `-h`, `--help` or `--version` after a command, the CLI prints the help or version instead of running the command. The CLI writes results to standard output and diagnostics to standard error. A failed command exits with status 1.

## Create a Docker Compose installation

`delino-gateway init [DIR]` writes `compose.yaml`, `.env` and `.gitignore` to `DIR`, which defaults to `delino-gateway`. It needs no database, network or Docker. All files are new and only their owner can read them. The output never contains the secrets in `.env`. Follow the [installation steps](../../oss-servers/gateway/README.md#install-with-docker-compose) to start the gateway and create the owner.

| Option        | Behavior                                                                                                                                                                                     |
| ------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--image REF` | Gateway image. Defaults to the published image for the command's version. A development build has no published image, so you must supply one, for example an image that you built.           |
| `--port PORT` | Port on `127.0.0.1`. Defaults to 8080.                                                                                                                                                       |
| `--dry-run`   | Print the file names, image and URL without writing a file.                                                                                                                                  |
| `--json`      | Print `Directory`, `Image`, `URL` and `Files`. Each file has a `Name` and a `Status` of `created`, `exists` or `planned`. `Image` and `URL` are absent when the installation already exists. |

The command never replaces a file. For an existing installation it reports the files and exits with status 0. It fails when only one of `compose.yaml` and `.env` is present, when the directory contains another Compose project, or when an existing `.gitignore` does not exclude `.env`.

## Start an installation

Configure the database and installation key on the gateway host. Run the bootstrap command on that host once. Supply the password from a secret manager through a pipe or set `DELINO_GATEWAY_PASSWORD` in the process environment.

```sh
delino-gateway bootstrap owner@example.org
delino-gateway serve
```

The first command creates the owner and prints the session. Protect this output as a credential. If an owner already exists, sign in instead. The second command starts the gateway. Release binaries include the web console. For a source build, follow the [installation instructions](../../oss-servers/gateway/README.md#start-a-local-installation) to include it. Send SIGTERM or press Ctrl+C to stop it. The gateway stops accepting connections and waits up to 15 seconds for requests in progress. Queued requests and requests that the gateway has not accepted yet get status 503 without contacting a provider. If requests or Realtime sessions remain after 15 seconds, the gateway cancels them and exits with status 1. Their outcomes stay uncertain until you [reconcile them](../../oss-servers/gateway/OPERATIONS.md#incident-response). Allow at least 35 seconds before your process manager forces the process to stop.

## Sign in

Add `--save` to keep the login for later commands. The CLI asks the server for your account and default workspace and stores the login in the OS keychain.

```bash
read -rs -p 'Password: ' password
printf '\n'
printf '%s\n' "$password" | delino-gateway login owner@example.org --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

A personal session ends after 12 hours. For an AI agent or another program, save a service token instead. Pipe it from your secret manager. The example reads a file that only you can read.

```sh
delino-gateway login --token --save --url https://gateway.example.org < service-token
```

- The saved server and workspace are the defaults for later commands. The token goes only to the exact URL that you saved it for. Pass `--url` and `--workspace` to select others. Sign in again with `--workspace ID` to change the saved workspace.
- `DELINO_GATEWAY_TOKEN` wins over a saved login. The CLI then ignores the saved server and workspace.
- Without a usable keychain, the CLI stores the token without encryption in `delino-gateway/logins.json` in your user configuration directory (for example `~/.config`) and tells you. Only your user can read the file. Set `DELINO_GATEWAY_LOGIN_STORE=file` when you sign in on a host where the keychain is locked, such as for a scheduled job.
- `delino-gateway whoami` checks the login with the server and shows the server, account, workspace and expiry. It never shows a token.
- `delino-gateway logout` ends the session on the server and deletes the saved login. A service token stays valid until a person calls `service.revoke`.
- If the CLI cannot verify the saved Logto destination of a Cloud refresh token, run `delino-gateway cloud login --save` again.

### Keep the session in memory

For a remote gateway, set `DELINO_GATEWAY_URL` to the HTTPS base URL. The following Bash example reads a password without echo and keeps the session in memory. It uses `jq` and assumes shell tracing is off.

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
IFS= read -rs -p 'Password: ' password
printf '\n'
session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
unset password
DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset session
export DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE
```

With a service account, supply its scoped token and workspace directly through the same environment variables. Inference keys do not grant management access. Without `--save`, the CLI never saves a session to disk. Clear the variables when finished. Revoke the session on the gateway to invalidate it immediately.

## Connect a coding agent

`delino-gateway setup CLIENT --model ALIAS` points a coding agent at a gateway. `CLIENT` is `claude-code`, `codex` or `opencode`. OpenCode 2 is required. The command supports Linux and macOS. Supply a virtual key in `DELINO_GATEWAY_KEY` or on standard input, or let the command issue one.

```sh
delino-gateway setup codex --model coding --issue-key --dry-run
delino-gateway setup codex --model coding --issue-key
delino-gateway setup codex --undo
```

| Option                 | Behavior                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ---------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--url URL`, `--cloud` | Gateway address. Defaults to `DELINO_GATEWAY_URL`, then with `--issue-key` to the server of your most recent [saved login](#sign-in), then to `http://127.0.0.1:8080`. `--cloud` selects Gateway Cloud and its login.                                                                                                                                                                                                                                             |
| `--model ALIAS`        | Gateway alias for all of the client's work, including background work.                                                                                                                                                                                                                                                                                                                                                                                            |
| `--context TOKENS`     | Context window of the alias. Without it, each client makes its own assumption about a model that it does not know. Claude Code assumes one million tokens.                                                                                                                                                                                                                                                                                                        |
| `--issue-key`          | Issue a virtual key named after the client and the computer. This needs a [saved login](#sign-in) for the address or `DELINO_GATEWAY_TOKEN`. With `--cloud` it needs a saved Cloud login or `DELINO_GATEWAY_CLOUD_TOKEN`. The workspace comes from `--workspace`, `DELINO_GATEWAY_WORKSPACE` for an installation, the saved login or the only workspace that you can access. If the command cannot confirm that the key was issued, it names the key to look for. |
| `--dry-run`            | Print the changes without writing them or issuing a key. The key is masked and previous values are not shown.                                                                                                                                                                                                                                                                                                                                                     |
| `--undo`               | Restore the settings that the command changed. A setting that changed after setup stays as it is and is reported. The key file also stays while a remaining setting reads it. The gateway keeps the virtual key until you revoke it.                                                                                                                                                                                                                              |

Setup records and displays the workspace of the key that it issues. If you run `--issue-key` again for the same address, it reuses the key without a login when you select the same workspace or omit the workspace. To change the workspace, run `setup CLIENT --undo`, revoke the old key with `rpc key.revoke`, then run setup for the new workspace. If the issued key has no recorded workspace, setup refuses to reuse it. Follow the same steps to issue a new key. If you replace the issued key with one you supply, setup clears the recorded workspace.

| Client      | Changed file                                                            | Settings                                                                                                                                                                                                                            |
| ----------- | ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code | `~/.claude/settings.json`, or in `CLAUDE_CONFIG_DIR`                    | `apiKeyHelper`, `ANTHROPIC_BASE_URL`, the model variables and, with `--context`, `CLAUDE_CODE_MAX_CONTEXT_TOKENS` in `env`. The command removes `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY` and cloud provider switches from `env`. |
| Codex       | `~/.codex/config.toml`, or in `CODEX_HOME`                              | `model`, `model_provider`, `model_context_window` with `--context`, and the tables under `model_providers.delino-gateway`. A command reads the key.                                                                                 |
| OpenCode    | `opencode.jsonc` or an existing `opencode.json` in `~/.config/opencode` | `model` and `providers.delino-gateway`. A `{file:...}` reference reads the key.                                                                                                                                                     |

The command keeps other settings, comments and formatting. It refuses a configuration directory inside a Git repository and a file that it cannot edit safely. It stores the key, the undo record and the backup with mode 0600 in `delino-gateway/setup` below your user configuration directory, for example `~/.config/delino-gateway/setup/codex.key`. The directory excludes itself from Git. Restart the client's running sessions after a change.

## Connect your own AI accounts

`delino-gateway account connect SERVICE` adds one of your own subscriptions or API accounts to your pool in one step. You need a [login](#sign-in) with the `manage_keys` permission. The free check, the status and the other `account` commands also need `view`. Add `--cloud` for Gateway Cloud.

```sh
delino-gateway account connect opencode-go --name go-1 --pool plans
delino-gateway account list
```

`SERVICE` is a service from `catalog.search`, such as `opencode-go`, `kimi-code` or `openrouter`. The command creates the missing providers, sends the key to the gateway in one `account.connect` call, waits up to 30 seconds for a free check and prints the status with the next steps. If the gateway refuses the call, nothing changes. Running the command again with the same `--name` replaces the key.

You must state that the account is your own and that the provider's terms allow you to use it through a gateway. Read the provider's policy first. Add `--own-account`, answer the question in the terminal or select the statement on the local page. Without the statement, the command saves nothing.

### Supply the key

The command never prints the key, never writes it to a file and never accepts it as an argument. The first available way in this table is the default. An option selects another way.

| Way                                                        | Behavior                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| ---------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_PROVIDER_KEY`                              | One key in the environment.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| Terminal, or `--open`                                      | Prints the page where you create the key and reads the key without echo. `--open` also opens the page.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| Standard input, or `--stdin`                               | One key from a pipe. If no data arrives for 20 seconds, the command continues with the next way. `--stdin` keeps waiting.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `--oauth` (for `openrouter`)                               | Opens a local page and then OpenRouter, where you approve a new key. Set defaults for that key with `--key-limit USD` and `--key-expiration 30-days`. The command refuses these two options when it gets the key in another way. With `--no-callback`, you enter the code that OpenRouter shows, for example on a remote host. If OpenRouter created a key that the gateway did not save, the command tells you to delete it at OpenRouter.                                                                                                                                                                                     |
| `--local-form`, when this computer has a graphical session | Prints and opens a page on `127.0.0.1` where you paste the key. The page has a random address, accepts one submission and closes after 10 minutes. An AI agent that runs the command does not see the key. On Linux, only your user and root can open the page.                                                                                                                                                                                                                                                                                                                                                                 |
| `--batch`                                                  | Several accounts of one service on standard input, one per line: `NAME=KEY`, or a JSON object with `Name`, `Secret` and the optional `Tier`, `Plan` and `ExpiresAt`. Needs `--own-account`. The command checks all lines first. If a line is not valid, it names that line and saves nothing. It then connects each account separately. The gateway can still refuse one of them, for example because the pool is full, and the others stay connected. If you interrupt the command, it makes no more calls, and each remaining account is `failed` with the error code `not_attempted`. With `--json`, the result is an array. |

Add `--no-browser` to print an address without opening it.

### Other options

| Option                                                          | Behavior                                                                                                                                                                                                                                                                                                                                       |
| --------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--tier N`                                                      | [Tier](../../oss-servers/gateway/OPERATIONS.md#pool-settings) in the pool. The default is 0 for a subscription and 1 for a metered key.                                                                                                                                                                                                        |
| `--plan NAME`, `--fee USD`, `--renews DATE`, `--cycle-months N` | [Plan](../../oss-servers/gateway/OPERATIONS.md#describe-a-plan) of the account, for its windows, renewal date and value.                                                                                                                                                                                                                       |
| `--key-expires DATE`                                            | Date when the provider key expires, for alerts.                                                                                                                                                                                                                                                                                                |
| `--test`, `--test-model ID`                                     | Send one short real request with this account. It can cost money. This needs the `manage` and `use` permissions. The command uses a temporary alias and a temporary virtual key and then removes both. If it cannot confirm that, the step `clean_up` names what can remain. Without a model ID, it uses the text model with the lowest price. |
| `--no-check`                                                    | Do not wait for the free check.                                                                                                                                                                                                                                                                                                                |
| `--json`                                                        | Print the result as JSON. `NextSteps` contains `Code`, `Text` and, when possible, `Command`.                                                                                                                                                                                                                                                   |

`Status` in the JSON result is `connected`, `unverified`, `rejected` or `failed`. `CheckedBy` names the reason: `provider_sign_in`, `usage_report`, `model_list`, `test_request` or `none`. An unverified account is saved, but nothing shows yet that the provider accepts its key. A failed account with the step `retry` has an unknown outcome, for example after a lost connection. List the accounts before you repeat the command. The command exits with status 1 when an account is rejected or not saved. When the call for an account fails, its text result shows the error `Code` and, if the gateway names one, the `Field`. Without `--batch`, the diagnostic also contains `code`, `request_id` and `field` when they are available.

### Manage connected accounts

- `delino-gateway account list` shows your accounts with their status, pools and most important next step. A person with the `manage` permission also sees other people's accounts.
- `delino-gateway account status [NAME]` shows the plan windows, models, aliases and all next steps. Add `--test` to send one test request with the account.
- `delino-gateway account reconnect NAME` replaces an account's key and ends its block. You can supply the key in the same ways, except with `--batch`. Add `--own-account` if the gateway asks you to confirm the account again.
- `delino-gateway account remove NAME` deletes the key from the gateway and the account from its pools. It asks first, or needs `--yes`. The key stays valid at the provider until you delete it there.

## Let an AI agent operate the gateway

Install the [Delino CLI](https://docs.delino.io/guide/getting-started/downloads). Its shared command `delino mcp` is an MCP server over standard input and output. It works with your own installation or, if you add `--cloud`, with Gateway Cloud. It uses your [saved login](#sign-in). Register it in the user-level configuration of your client, and restart the client:

```sh
delino mcp install claude-code --dry-run
delino mcp install claude-code
delino mcp install claude-code --undo
```

`CLIENT` is `claude-code`, `codex` or `opencode` (OpenCode 2). For another client, register the command `delino` with the argument `mcp`. The command changes only its own entry and keeps a backup. The entry contains no token.

| Client      | Changed file                                                            | Entry                |
| ----------- | ----------------------------------------------------------------------- | -------------------- |
| Claude Code | `~/.claude.json`, or in `CLAUDE_CONFIG_DIR`                             | `mcpServers.delino`  |
| Codex       | `~/.codex/config.toml`, or in `CODEX_HOME`                              | `mcp_servers.delino` |
| OpenCode    | `opencode.jsonc` or an existing `opencode.json` in `~/.config/opencode` | `mcp.servers.delino` |

| Option                            | Behavior                                                                                                                                                 |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--allow read`                    | The default. The agent sees the overview, diagnosis, accounts, pools, aliases, models, prices, usage and configuration.                                  |
| `--allow configure`               | Adds pools, aliases, price reviews, the policy and the configuration. You can change these settings back.                                                |
| `--allow manage`                  | Adds accounts, client keys and deletion.                                                                                                                 |
| `--cloud`, `--url`, `--workspace` | Select the gateway and the workspace, as for other commands. `mcp install` writes these options and `--allow` to the entry. Run it again to change them. |
| `--no-browser`                    | Return a page's address to the agent instead of opening a browser.                                                                                       |

Use `search` with `() => tools.map(t => t.name)` and `execute` with `async () => call("gateway_overview")`. Use `--service gateway` to exclude OwnSand, SandCrew, SandFlow and SandRun operations when any of those services are configured. Remove old manual entries and register the shared server once.

The login still limits every call. For an agent, create a [service account](../../oss-servers/gateway/OPERATIONS.md#people-service-accounts-and-keys) with only the permissions that it needs, and save its token.

The agent never sees a provider key. `connect_account` opens the same [local page](#supply-the-key) as `account connect`, and the agent waits for the result. A removal, a new key, a policy or a complete configuration needs your approval. If the client can show a dialog, it asks you. Otherwise the agent gets a preview with a confirmation value for exactly this change, and it must show you the preview first.

`delino-gateway skill` prints an agent skill with the usual procedures. `delino-gateway skill install CLIENT` installs it for one client, and `--undo` removes it. The command does not replace a different skill with the same name.

## Run a management operation

Use `delino-gateway rpc ACTION` for any v1 management action available to your account. The gateway checks permissions and audits the action. Without `--input`, the CLI sends an empty object. Pass one UTF-8 JSON object using `--input FILE` or `--input -` for standard input. Pipe secret values directly from a trusted source. Do not put credentials in shell history or CI logs.

```sh
delino-gateway rpc identity.list
delino-gateway rpc policy.get --json
printf '%s\n' '{"Name":"automation"}' | delino-gateway rpc key.issue --input - --json
delino-gateway rpc request.list
delino-gateway rpc usage.get --json
```

Run `delino-gateway actions` to list the actions that the gateway supports. Run `delino-gateway actions ACTION` to see the input schema and an example. Both need a [saved login](#sign-in) or `DELINO_GATEWAY_TOKEN`. Add `--json` for the complete description, including the fields that carry a secret.

```sh
delino-gateway actions
delino-gateway actions alias.set
```

If the gateway rejects an input, the diagnostic also contains `message`, `field` and `hint`. The field is a JSON Pointer into the input, such as `/Routes/0/Provider`. With `--json`, the diagnostic is one JSON object.

Issuing a key changes the workspace. Store the returned token securely as soon as you issue it. Avoid recording command output in a shared terminal or log.

| Option or variable                           | Behavior                                                                                                                                                                                                                                                                                                                                            |
| -------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--url URL`, `DELINO_GATEWAY_URL`            | Base URL for login and RPC. Without it, a command uses the server of your most recent [saved login](#sign-in), or `http://127.0.0.1:8080`. Password sign-in, and `setup` with a key that you supply, ignore the saved server. HTTP requires a literal loopback IP. The client rejects redirects, embedded credentials, query strings and fragments. |
| `--workspace ID`, `DELINO_GATEWAY_WORKSPACE` | Workspace for scoped actions. Without it, a saved login supplies its workspace. Actions outside a workspace need none.                                                                                                                                                                                                                              |
| `DELINO_GATEWAY_TOKEN`                       | Session or service account bearer token for protected RPCs.                                                                                                                                                                                                                                                                                         |
| `DELINO_GATEWAY_CLOUD_TOKEN`                 | Access token or service token for Gateway Cloud. It wins over a saved Cloud login.                                                                                                                                                                                                                                                                  |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID`       | UUID of your organization in [Gateway Cloud](../../oss-servers/gateway/CLOUD.md). Needed with your own sign-in, not with a service token.                                                                                                                                                                                                           |
| `DELINO_GATEWAY_KEY`                         | Virtual key for `setup`. If empty, `setup` reads the key from standard input.                                                                                                                                                                                                                                                                       |
| `DELINO_GATEWAY_PROVIDER_KEY`                | Provider key for `account connect` and `account reconnect`.                                                                                                                                                                                                                                                                                         |
| `DELINO_GATEWAY_PASSWORD`                    | Password for bootstrap and login. If empty, pipe one line of at most 4096 bytes including its optional trailing newline. The CLI refuses interactive input with echo.                                                                                                                                                                               |
| `--save`, `--token`                          | Save a login, and read a service token from standard input instead of signing in. Only for `login` and `cloud login`.                                                                                                                                                                                                                               |
| `DELINO_GATEWAY_LOGIN_STORE`                 | `keychain` (default, with the file as a fallback) or `file`. Selects where `--save` keeps the token.                                                                                                                                                                                                                                                |
| `--json`                                     | Print the action result as JSON. The default text view includes the Request ID when supplied.                                                                                                                                                                                                                                                       |
| `NO_COLOR`                                   | Set a nonempty value to disable color on terminal errors.                                                                                                                                                                                                                                                                                           |

Options override environment variables, and those override a saved login. The client accepts up to 64 MiB of action input and a 64 MiB Connect response. The gateway accepts a request of up to 16 MiB, or 64 MiB for `backup.restore`. Each call times out after two minutes. The CLI does not retry mutations automatically. If the outcome is unclear, check current state and the audit log before resubmitting. Use the Request ID from the diagnostic to investigate a denial. To report an issue, email [support@delino.io](mailto:support@delino.io). Exclude credentials and private inputs from support requests.
