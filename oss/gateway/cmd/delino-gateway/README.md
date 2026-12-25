# Delino Gateway command reference · v1

Run `delino-gateway help` for the command list and `delino-gateway version` for the installed version. If you add `-h`, `--help` or `--version` after a command, the CLI prints the help or the version and does not run the command. The CLI writes results to standard output and diagnostics to standard error. A failed command exits with status 1.

## Create a Docker Compose installation

`delino-gateway init [DIR]` writes `compose.yaml`, `.env` and `.gitignore` to `DIR`, which defaults to `delino-gateway`. It needs no database, network or Docker. All files are new and only their owner can read them. The output never contains the secrets in `.env`. Follow the [installation steps](../../README.md#install-with-docker-compose) to start the gateway and create the owner.

| Option        | Behavior                                                                                                                                                                                     |
| ------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--image REF` | Gateway image. Defaults to the published image of the version of the command. A development build has no published image, so you must supply one, for example an image that you built.       |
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

The first command creates the owner and prints the session. Protect this output as a credential. If an owner already exists, sign in instead. The second command starts the gateway. Release binaries include the web console. For a source build, follow the [installation instructions](../../README.md#start-a-local-installation) to include it. Send SIGTERM or press Ctrl+C to stop it. The gateway stops accepting connections and waits up to 15 seconds for requests in progress. Queued requests and requests that have not passed admission answer 503 without contacting a provider. If requests or Realtime sessions remain after 15 seconds, the gateway cancels them and exits with status 1. Their outcomes stay uncertain until you [reconcile them](../../OPERATIONS.md#incident-response). Allow at least 35 seconds before your process manager forces the process to stop.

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

- The saved server and workspace are the defaults of later commands. The token goes only to the exact URL that you saved it for. Pass `--url` and `--workspace` to select others. Sign in again with `--workspace ID` to change the saved workspace.
- `DELINO_GATEWAY_TOKEN` wins over a saved login. The CLI then ignores the saved server and workspace.
- Without a usable keychain, the CLI stores the token without encryption in `delino-gateway/logins.json` in your user configuration directory (for example `~/.config`) and tells you. Only your user can read the file. Set `DELINO_GATEWAY_LOGIN_STORE=file` when you sign in on a host where the keychain is locked, such as for a scheduled job.
- `delino-gateway whoami` checks the login with the server and shows the server, account, workspace and expiry. It never shows a token.
- `delino-gateway logout` ends the session on the server and deletes the saved login. A service token stays valid until a person calls `service.revoke`.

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

| Option                 | Behavior                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--url URL`, `--cloud` | Gateway address. Defaults to `DELINO_GATEWAY_URL`, then with `--issue-key` to the server of your most recent [saved login](#sign-in), then to `http://127.0.0.1:8080`. `--cloud` selects Gateway Cloud and its login.                                                                                                                                                                                                                                            |
| `--model ALIAS`        | Gateway alias for all work of the client, including background work.                                                                                                                                                                                                                                                                                                                                                                                             |
| `--context TOKENS`     | Context window of the alias. Without it, each client uses its own assumption for a model that it does not know. Claude Code assumes one million tokens.                                                                                                                                                                                                                                                                                                          |
| `--issue-key`          | Issue a virtual key named after the client and the computer. This needs a [saved login](#sign-in) for the address or `DELINO_GATEWAY_TOKEN`. With `--cloud` it needs a saved Cloud login or `DELINO_GATEWAY_CLOUD_TOKEN`. The workspace comes from `--workspace`, `DELINO_GATEWAY_WORKSPACE` (not with `--cloud`) or the saved login, or is the only workspace that you can access. A repeated command keeps the key that it issued before for the same address. |
| `--dry-run`            | Print the changes without a write or a new key. The key is masked and previous values are not shown.                                                                                                                                                                                                                                                                                                                                                             |
| `--undo`               | Restore the settings that the command changed. A setting that changed after setup stays as it is and is reported. The key file also stays while a remaining setting reads it. The gateway keeps the virtual key until you revoke it.                                                                                                                                                                                                                             |

| Client      | Changed file                                                            | Settings                                                                                                                                                                       |
| ----------- | ----------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Claude Code | `~/.claude/settings.json`, or in `CLAUDE_CONFIG_DIR`                    | `apiKeyHelper`, `ANTHROPIC_BASE_URL` and the model variables in `env`. The command removes `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY` and cloud provider switches from `env`. |
| Codex       | `~/.codex/config.toml`, or in `CODEX_HOME`                              | `model`, `model_provider`, `model_context_window` with `--context`, and the tables under `model_providers.delino-gateway`. A command reads the key.                            |
| OpenCode    | `opencode.jsonc` or an existing `opencode.json` in `~/.config/opencode` | `model` and `providers.delino-gateway`. A `{file:...}` reference reads the key.                                                                                                |

The command keeps other settings, comments and formatting. It refuses a configuration directory inside a Git repository and a file that it cannot edit safely. It stores the key, the undo record and the backup with mode 0600 in `delino-gateway/setup` below your user configuration directory, for example `~/.config/delino-gateway/setup/codex.key`. The directory excludes itself from Git. Restart running sessions of the client after a change.

## Run a management operation

Use `delino-gateway rpc ACTION` for any v1 management action available to your account. The gateway checks permissions and audits the action. Without `--input`, the CLI sends an empty object. Pass one UTF-8 JSON object using `--input FILE` or `--input -` for standard input. Pipe secret values directly from a trusted source. Do not put credentials in shell history or CI logs.

```sh
delino-gateway rpc identity.list
delino-gateway rpc policy.get --json
printf '%s\n' '{"Name":"automation"}' | delino-gateway rpc key.issue --input - --json
delino-gateway rpc request.list
delino-gateway rpc usage.get --json
```

Run `delino-gateway actions` to list the actions that the gateway supports. Run `delino-gateway actions ACTION` to see the input schema and an example. Both need `DELINO_GATEWAY_TOKEN`. Add `--json` for the complete description, including the fields that carry a secret.

```sh
delino-gateway actions
delino-gateway actions alias.set
```

If the gateway rejects an input, the diagnostic also contains `message`, `field` and `hint`. The field is a JSON Pointer into the input, such as `/Routes/0/Provider`. With `--json`, the diagnostic is one JSON object.

Issuing a key changes the workspace. Store the returned token securely at issuance. Avoid recording command output in a shared terminal or log.

| Option or variable                           | Behavior                                                                                                                                                                               |
| -------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--url URL`, `DELINO_GATEWAY_URL`            | Base URL for login and RPC. Defaults to `http://127.0.0.1:8080`. HTTP requires a literal loopback IP. The client rejects redirects, embedded credentials, query strings and fragments. |
| `--workspace ID`, `DELINO_GATEWAY_WORKSPACE` | Current workspace. Defaults to empty for actions outside a workspace.                                                                                                                  |
| `DELINO_GATEWAY_TOKEN`                       | Session or service account bearer token for protected RPCs.                                                                                                                            |
| `DELINO_GATEWAY_KEY`                         | Virtual key for `setup`. If empty, `setup` reads the key from standard input.                                                                                                          |
| `DELINO_GATEWAY_PASSWORD`                    | Password for bootstrap and login. If empty, pipe one line of at most 4096 bytes including its optional trailing newline. The CLI refuses interactive input with echo.                  |
| `--save`, `--token`                          | Save a login, and read a service token from standard input in place of a sign-in. Only for `login` and `cloud login`.                                                                  |
| `DELINO_GATEWAY_LOGIN_STORE`                 | `keychain` (default, with the file as a fallback) or `file`. Selects where `--save` keeps the token.                                                                                   |
| `--json`                                     | Print the action result as JSON. The default text view includes the Request ID when supplied.                                                                                          |
| `NO_COLOR`                                   | Set a nonempty value to disable color on terminal errors.                                                                                                                              |

Options override environment variables, and those override a saved login. The client accepts up to 32 MiB of action input and a 64 MiB Connect response, subject to gateway limits. Each call times out after two minutes. The CLI does not retry mutations automatically. If the outcome is unclear, check current state and the audit log before resubmitting. Use the Request ID from the diagnostic to investigate a denial. Exclude credentials and private inputs from support requests.
