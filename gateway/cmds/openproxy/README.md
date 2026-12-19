# OpenProxy command reference · v1

Run `openproxy help` for the command list and `openproxy version` for the installed version. The CLI writes results to standard output and diagnostics to standard error. A failed command exits with status 1.

## Start an installation

Configure the database and installation key on the gateway host. Run the bootstrap command on that host once. Supply the password from a secret manager through a pipe or set `OPENPROXY_PASSWORD` in the process environment.

```sh
openproxy bootstrap owner@example.org
openproxy serve
```

The first command creates the owner and prints the session. Protect this output as a credential. If an owner already exists, sign in instead. The second command starts the gateway with the console. Send SIGTERM or press Ctrl+C to stop it.

## Sign in

For a remote gateway, set `OPENPROXY_URL` to the HTTPS base URL. The following Bash example reads a password without echo and keeps the session in memory. It uses `jq` and assumes shell tracing is off.

```bash
export OPENPROXY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
printf '\n'
session="$(printf '%s\n' "$password" | openproxy login owner@example.org --json)"
unset password
OPENPROXY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
OPENPROXY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset session
export OPENPROXY_TOKEN OPENPROXY_WORKSPACE
```

With a service account, supply its scoped token and workspace directly through the same environment variables. Inference keys do not grant management access. The CLI never saves a session to disk. Clear the variables when finished. Revoke the session on the gateway to invalidate it immediately.

## Run a management operation

Use `openproxy rpc ACTION` for any v1 management action available to your account. The gateway checks permissions and audits the action. Without `--input`, the CLI sends an empty object. Pass one UTF-8 JSON object using `--input FILE` or `--input -` for standard input. Pipe secret values directly from a trusted source. Do not put credentials in shell history or CI logs.

```sh
openproxy rpc identity.list
openproxy rpc policy.get --json
printf '%s\n' '{"Name":"automation"}' | openproxy rpc key.issue --input - --json
openproxy rpc request.list
openproxy rpc usage.get --json
```

Issuing a key changes the workspace. Store the returned token securely at issuance. Avoid recording command output in a shared terminal or log.

| Option or variable                      | Behavior                                                                                                                                                                               |
| --------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--url URL`, `OPENPROXY_URL`            | Base URL for login and RPC. Defaults to `http://127.0.0.1:8080`. HTTP requires a literal loopback IP. The client rejects redirects, embedded credentials, query strings and fragments. |
| `--workspace ID`, `OPENPROXY_WORKSPACE` | Current workspace. Defaults to empty for actions outside a workspace.                                                                                                                  |
| `OPENPROXY_TOKEN`                       | Session or service account bearer token for protected RPCs.                                                                                                                            |
| `OPENPROXY_PASSWORD`                    | Password for bootstrap and login. If empty, pipe one line of at most 4096 bytes including its optional trailing newline. The CLI refuses interactive input with echo.                  |
| `--json`                                | Print the action result as JSON. The default text view includes the Request ID when supplied.                                                                                          |
| `NO_COLOR`                              | Set a nonempty value to disable color on terminal errors.                                                                                                                              |

Options override environment variables. The client accepts up to 32 MiB of action input and a 64 MiB Connect response, subject to gateway limits. Each call times out after two minutes. The CLI does not retry mutations automatically. If the outcome is unclear, check current state and the audit log before resubmitting. Use the Request ID from the diagnostic to investigate a denial. Exclude credentials and private inputs from support requests.
