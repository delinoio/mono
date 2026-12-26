# cmds-delino-cli foundation contract

## Scope

This contract owns the shared parts of the `delino` command, component `delino-cli` of [`delino-cli`](project-delino-cli.md), at `cmds/delino/`:

- `cmds/delino/main.go`: process entry point, interrupts and output streams.
- `cmds/delino/internal/cli`: shared commands and the selection of a service.
- `cmds/delino/internal/signin`: the sign-in and the access tokens of the services.
- `cmds/delino/internal/term`: colors, escaping of untrusted text and the log format.
- `cmds/delino/internal/version`: the release version.

The credential file is in `cmds/internal/credstore` and the Logto device flow is in `internal/logto`. The command uses Apache-2.0 and must not import code from `servers/`.

## Runtime and Language

- Go in the root module, without cgo.
- Targets: Linux, macOS and Windows on `amd64` and `arm64`.
- Release builds set `github.com/delinoio/mono/cmds/delino/internal/version.Version`. Other builds report `dev`.

## Users and Operators

- People who use the hosted Delino services from a terminal.
- Programs and CI jobs that use an API key of a service.

## Interfaces and Contracts

### Commands

| Command          | Purpose                                             |
| ---------------- | --------------------------------------------------- |
| `delino login`   | Sign in once for every service.                     |
| `delino logout`  | Delete the stored sign-in and revoke it.            |
| `delino whoami`  | Show the stored sign-in. It sends no request.       |
| `delino version` | Print the version. `delino --version` is a synonym. |
| `delino help`    | Print the usage. `-h` and `--help` are synonyms.    |

- The shared commands take no operands. They accept `--output text|json`, `--no-color`, `--verbose` and `--help` after the command name.
- `delino <service> ...` passes all later arguments to the service. The contract of the service owns its flags, commands and exit statuses.
- Exit statuses of the shared commands: `0` for success, `1` for a failure, `2` for a usage error and `130` after an interrupt.
- Results go to standard output. Prompts, warnings and errors go to standard error. A failed write of a result exits with `1`.
- `--no-color` and a non-empty `NO_COLOR` turn color off. An empty `NO_COLOR` counts as unset.
- Text output escapes control characters and other non-printable characters of every value that a server or the user supplied.
- The first interrupt cancels the command. A second interrupt ends the process.

### Sign-in

- `delino login` uses the Logto device authorization flow. The program is one Logto native application with device flow and `offline_access`.
- One sign-in requests every service of this table. The [access token of a service](repository-auth-contract.md#token-validation) is valid for that service only.

| Service   | API resource                    | Scope         | Variable that replaces the sign-in |
| --------- | ------------------------------- | ------------- | ---------------------------------- |
| `ownsand` | `https://ownsand.api.delino.io` | `ownsand:use` | `OWNSAND_API_KEY`                  |
| `sandrun` | `https://sandrun.api.delino.io` | `sandrun:use` | `SANDRUN_API_KEY`                  |

- An interrupt before `delino login` writes `credentials.json` keeps the previous sign-in, removes the new keychain entry and exits with `130`. When the keychain has not answered, the command first waits up to 5 seconds for it. An entry that the keychain stores after the process ended can stay. The command does not revoke its new token: Logto uses one grant for all sign-ins of a browser session to the application, so a revocation could also end the previous sign-in.
- Logto issues an access token only for a resource that the device authorization named. When a release adds a service, a stored sign-in does not cover it. The commands of that service then tell the user to run `delino login` again; the other services keep working.
- `DELINO_LOGTO_ENDPOINT` and `DELINO_LOGTO_APP_ID` select the tenant and the application. The program has no built-in values, because the shared tenant has no registered application for it yet. Before a release that offers the sign-in, register the application, assign the scopes of the table and record its ID here.
- The stored sign-in records its tenant and application. When one of the variables names another value, a command fails before it sends a request.
- Rejected values of `expires_in` and `interval`, response limits, redirects within the tenant origin and OAuth error messages follow `internal/logto`.

### Access tokens

Logto rotates the refresh token on each use. When a spent refresh token returns, Logto revokes the whole sign-in, for every service. Only one process at a time therefore spends the refresh token:

- A command uses the stored access token of its service until one minute before its expiry.
- To get a new one, it takes the refresh lock, reads the stored sign-in again and uses an access token that another command stored meanwhile. Otherwise it sends the refresh token, stores the rotated token with the new access token and releases the lock.
- The wait for the lock ends at the cancellation or the deadline of the command, or after 60 seconds.
- A command that is canceled during the token request returns at once. The request still finishes, for at most 30 seconds, and the process waits up to 10 seconds for it before it exits.
- When another command signed out or signed in again, a running command does not use its old tokens, even when they are still valid. It therefore reads the stored sign-in again each time it needs an access token. It reports the change and tells the user what to do.

`delino logout` takes the same lock, deletes the stored sign-in and then revokes it. When Logto does not confirm the revocation, the command prints a warning and succeeds. An interrupt before the deletion keeps the stored sign-in. An interrupt during the revocation prints the same warning and exits with `130`. When the keychain does not delete the entry of the refresh token, the command still sends the revocation. It then fails and tells the user to delete the entry. An access token stays valid until it expires.

## Storage

- Configuration directory: `<user configuration directory>/delino`, or `DELINO_CONFIG_DIR`.
- `credentials.json` holds the session ID, the tenant, the application, the user ID, the covered resources and the access tokens. `credentials.lock` and `refresh.lock` hold no secret.
- The refresh token is in the OS keychain (macOS Keychain, Windows Credential Manager or the Linux Secret Service) under the service `delino`. Each write uses a new random entry name and then deletes the previous entry. When the keychain is missing, refuses the entry or does not answer in 20 seconds, the refresh token stays in `credentials.json` and `delino login` says so. `DELINO_LOGIN_STORE=file` selects the file directly, for a host where the keychain is locked.
- Only the user can read the files: mode `0600` in a `0700` directory on Linux and macOS, and a protected ACL on Windows. The program replaces a file atomically.
- A service keeps its own settings in a subdirectory with its service name.

## Security

- Tokens and device codes never appear in output, errors or logs.
- The refresh token goes only to the tenant that issued it.
- Secrets never come from command-line arguments, because other local users can read them.

## Logging

`--verbose` writes `log/slog` records to standard error, one escaped line for each record. Without it, the shared commands write no records.

## Build and Test

- `go test ./cmds/delino/... ./cmds/internal/... ./internal/logto`.
- `GOOS=darwin go vet ./cmds/delino/...` and `GOOS=windows go vet ./cmds/delino/...`.
- `cmds/delino/internal/signin/signintest` is a fake tenant with the rotation and revocation rules of Logto. A test of a token change uses it.

## Dependencies and Integrations

- `internal/logto`, `cmds/internal/credstore` and `github.com/zalando/go-keyring` (MIT) for the OS keychain.
- Logto: [device flow](https://docs.logto.io/quick-starts/device-flow).

## Change Triggers

- Update this contract with a change of a shared command, the sign-in, the storage or the distribution.
- Update the service table, `signin.Services` and the Logto application together when a service joins.
- Update the [authentication contract](repository-auth-contract.md) when a credential of the program changes.

## References

- [Project index](project-delino-cli.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Development and CI](repository-workflow-contract.md)
