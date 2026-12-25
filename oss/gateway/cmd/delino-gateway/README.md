# Delino Gateway command reference · v1

Run `delino-gateway help` for the command list and `delino-gateway version` for the installed version. If you add `-h`, `--help` or `--version` after a command, the CLI prints the help or the version and does not run the command. The CLI writes results to standard output and diagnostics to standard error. A failed command exits with status 1.

## Start an installation

Configure the database and installation key on the gateway host. Run the bootstrap command on that host once. Supply the password from a secret manager through a pipe or set `DELINO_GATEWAY_PASSWORD` in the process environment.

```sh
delino-gateway bootstrap owner@example.org
delino-gateway serve
```

The first command creates the owner and prints the session. Protect this output as a credential. If an owner already exists, sign in instead. The second command starts the gateway. Release binaries include the web console. For a source build, follow the [installation instructions](../../README.md#start-a-local-installation) to include it. Send SIGTERM or press Ctrl+C to stop it. The gateway stops accepting connections and waits up to 15 seconds for requests in progress. Queued requests and requests that have not passed admission answer 503 without contacting a provider. If requests or Realtime sessions remain after 15 seconds, the gateway cancels them and exits with status 1. Their outcomes stay uncertain until you [reconcile them](../../OPERATIONS.md#incident-response). Allow at least 35 seconds before your process manager forces the process to stop.

## Sign in

For a remote gateway, set `DELINO_GATEWAY_URL` to the HTTPS base URL. The following Bash example reads a password without echo and keeps the session in memory. It uses `jq` and assumes shell tracing is off.

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
printf '\n'
session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
unset password
DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset session
export DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE
```

With a service account, supply its scoped token and workspace directly through the same environment variables. Inference keys do not grant management access. The CLI never saves a session to disk. Clear the variables when finished. Revoke the session on the gateway to invalidate it immediately.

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
| `DELINO_GATEWAY_PASSWORD`                    | Password for bootstrap and login. If empty, pipe one line of at most 4096 bytes including its optional trailing newline. The CLI refuses interactive input with echo.                  |
| `--json`                                     | Print the action result as JSON. The default text view includes the Request ID when supplied.                                                                                          |
| `NO_COLOR`                                   | Set a nonempty value to disable color on terminal errors.                                                                                                                              |

Options override environment variables. The client accepts up to 32 MiB of action input and a 64 MiB Connect response, subject to gateway limits. Each call times out after two minutes. The CLI does not retry mutations automatically. If the outcome is unclear, check current state and the audit log before resubmitting. Use the Request ID from the diagnostic to investigate a denial. Exclude credentials and private inputs from support requests.
