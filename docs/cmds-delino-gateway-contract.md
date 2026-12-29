# Delino Gateway Operator command

## Scope

The operator command lives in `cmds/delino-gateway/`.

## Runtime and Language

Go. Ship one binary with the embedded console and server. Changesets versions the private, release-only `delino-gateway` package for [distribution](packages-delino-gateway-contract.md).

## Users and Operators

Installation owners, people and CI service accounts.

## Interfaces and Contracts

Serve the installation, bootstrap its first owner locally once, then invoke the same versioned management operations as the console. Offer JSON and readable text output. Text output of a management result shows each control or format character, also in a nested value or key, as an escape sequence. This includes next-step texts and commands, error lines and `mcp install` previews, and no such character is removed. A nested value stays a JSON document with the same data. JSON output keeps the result of the server. A `-h`, `--help` or `--version` flag that follows a command prints the help or the version and does not run that command: it sends no request, opens no installation database, starts no server and reads no password or input. Unknown options are still rejected.

`actions [ACTION]` prints the result of [`action.describe`](protos-delino-gateway-contract.md#action-descriptions). Without `ACTION`, the text output has one line for each action. For a failed management call, print `message`, `field` and `hint` of the typed `Failure` detail next to the code in text and JSON diagnostics. This includes `account` commands: the diagnostic of one account that is not a batch names the failed call, and the text result of each failed account shows its code and field. Print no field when the refusal has none. Never print the untyped message of a response, because an intermediary can repeat the input in it.

`init [DIR]` writes a Docker Compose installation without network access: `compose.yaml` with the gateway and PostgreSQL, a `.env` with a random `MASTER_KEY` and database password, and a `.gitignore` for `.env`. Pin the gateway image to the version of the command, and require `--image` for a development build. Publish the gateway only on `127.0.0.1` and publish no PostgreSQL port. Give each installation its own Compose project name, so that two installations never share a volume. Never replace an existing file or key. Keep an existing `.gitignore` that excludes `.env`, and refuse one that does not before any secret is written. Report a complete installation as it is, and refuse a partial one or another Compose project. Support `--dry-run` and `--json`, and never print a secret.

The optional `cloud` commands target the [Cloud API](servers-gateway-api-contract.md). Register a native Logto application with device authorization and offline access. `cloud login` requests `gateway:manage` for `https://gateway.api.delino.io`. It prints the verification instructions on stderr. Without `--save`, it returns the short-lived access token on stdout and discards the refresh token after the resource exchange. Configure the tenant and application with `DELINO_GATEWAY_LOGTO_ENDPOINT` and `DELINO_GATEWAY_LOGTO_APP_ID`.

Use `DELINO_GATEWAY_CLOUD_TOKEN` only for Cloud. Cloud defaults to the resource URL and accepts an explicit `--url`. It ignores local server and token settings. Use `cloud rpc` for hosted management and `cloud register`, `list`, `get`, `publish`, `rotate` and `revoke` for Hybrid. See the [Cloud guide](../oss-servers/gateway/CLOUD.md).

`setup claude-code|codex|opencode` points a coding agent at a gateway alias. It supports Linux and macOS. Use only configuration that the client documents, in its user-level file. Refuse a directory inside a Git repository. Keep unrelated settings, comments and formatting, compare the decoded result with the intended change before a write, replace the file atomically and never write over a concurrent change. In TOML, treat two NaN values as equal during decoded-tree comparisons while comparing every other value strictly. Store the virtual key with mode 0600 in a separate file that the client reads through its documented helper or file reference. Store the undo record and the first backup next to it. Do not replace the private files when another setup finished meanwhile, or when another setting reads the key file for a different gateway. When a write fails, restore the previous key file, undo record and backup. Name an issued key that is not in use. `--undo` restores only values that still equal what the command wrote. It keeps the key file while a remaining setting refers to it, the backup when the configuration file no longer exists, and a link that replaced the file. A repeated `--undo` completes an interrupted one. Never print a key or a previous value.

`--issue-key` calls `key.issue` once per client and address, with a name from the client and the host. It takes the address, token and workspace from the [saved login](#saved-logins) rules and sends a token only to its own server. When setup issues a key, it saves the workspace used by `key.issue` in the undo record and shows it in text and JSON results. Keep the workspace while setup uses the stored key. Clear it when setup replaces the key with one that the user supplies.

When `--issue-key` finds a stored issued key for the address, reuse it without a login if the user selects the same workspace or leaves it unspecified. Take an explicit workspace from `--workspace` or, for an installation, `DELINO_GATEWAY_WORKSPACE`. If that workspace differs from the one in the record, refuse before writing any files. Name both workspaces and tell the user to run `--undo` and revoke the old key before issuing another one. If an older record has no workspace, keep the key. Show a note about the unknown workspace only if the user selected a workspace.

`--dry-run` changes no client configuration and issues no key. With `--issue-key`, it checks the same reuse rules. If there is no key to reuse, it checks the login, which can refresh a saved Cloud login.

For Gateway Cloud with a shared directory, set `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` to the organization UUID for hosted user requests, including Hybrid management. The command does not send the setting to local installations. Service tokens retain their own scope.

### Own upstream accounts

`account connect SERVICE --name NAME --pool POOL` is the single step to add an upstream account of the caller. It resolves the server with `login.Resolve` and works the same for an installation and, with `--cloud`, for Gateway Cloud. `cmds/delino-gateway/internal/connect` owns the steps, so that other client surfaces reuse them.

- Read the key from `DELINO_GATEWAY_PROVIDER_KEY`, standard input, a terminal prompt without echo, the local page or the OpenRouter sign-in. Never accept it as an argument, print it, log it or write it to disk. Send it in exactly one `account.connect` or `credential.set` call. Never repeat an unknown option or a bad line, because a person can paste the key in the wrong place.
- Reject provider key input that starts with `dgv_`, `dge_`, `dgs_`, `dgsa_`, `dgh_`, `dgi_` or `dgr_` before sending the key to the gateway. These prefixes identify Delino Gateway credentials. Omit the supplied value from the error.
- Require an explicit statement of the person that the account is their own and that the provider's terms allow the use. Accept `--own-account`, the answer in a terminal or the check box on the local page. Never set it for the person. `reconnect` keeps the recorded statement. It sends a new one only for `--own-account` or the check box on the local page. Suggested reconnect commands omit `--own-account`. If the gateway asks for a new statement, the guidance tells the person to read the provider's policy and add the flag themselves only if they can make the statement.
- Validate the name, the pool, the tier and the plan of the options before any other step, because the OpenRouter sign-in creates a key.
- `--batch` validates all lines before the first call: the form and size of each key, the name, the tier, the plan, duplicate names and the number of accounts. The gateway owns these rules, and `account.connect` applies the same `ValidateAccount`. An error names the line and the field, and never a value. After the first call, only a reason that depends on the workspace can refuse an account, such as a name of another person or a full pool. Each account succeeds or fails completely, and the result has one entry for each. An interrupt or a termination signal stops further calls. Each account without a call is `failed` with the error code `not_attempted` and no `retry` step, so the summary counts all accounts and the command exits with status 1. A call that the signal ends has an unknown outcome.
- `account connect` needs only `manage_keys`. Without `view`, take the facts of the service from the catalog of the command, let the gateway decide about an unknown service, and report the account as saved without a status.
- After the call, wait for the usage report and the model index that the scheduler of the gateway reads with the new key. A list that the provider returned for another key is not evidence, so read `ModelListAt` of the account. Do not call `model.sync` for the check, because a wrong key would mark the index of the provider as stale for the other accounts. A model index that the vendor shows without a key is not evidence. Poll with increasing pauses, because each call adds an audit entry.
- Send a real test request only for `--test`, and say that it can cost money. Use a temporary alias with a route to exactly this account and a virtual key for one request that expires after ten minutes. Remove both in every case. Report each one whose removal the gateway did not confirm. Without a selected model, use the text model with the lowest known price, also one with the zero rates of a plan. When the provider refuses the key, report `rejected` with the step `reconnect`.
- Report a typed status and typed next steps with commands. Offer a model sync only for a provider that permits `/v1/models`, and `model.set` for the others. Quote the text of a provider, such as a model ID, in each command.

The local page listens on a random port of `127.0.0.1` at a path with 256 random bits. It accepts one submission and closes after it, after 10 minutes or with the command. Accept a request only with the exact `Host`, and a submission only with the exact `Origin`, without a cross-site `Sec-Fetch-Site`, and with the token of the page. Send `no-store` and a content security policy that permits no script, no external resource and no frame. Do not log requests.

The OpenRouter sign-in follows its [documented PKCE flow](https://openrouter.ai/docs/guides/overview/auth/oauth) with `S256`. The verifier stays in the process. The callback uses `localhost`, because OpenRouter documents only that name, on the same server and with a random path and `state`. `--no-callback` omits the callback and asks for the code. No other provider has a sign-in flow. Never reuse the login of another tool. `--key-limit` and `--key-expiration` set defaults only for the key that this sign-in creates, so refuse them for every other way to get the key: an option that selects another way while the arguments are parsed, and an automatic choice of another way before the key is used.

### MCP server

`mcp [--allow read|configure|manage]` serves one MCP client on the standard streams for an installation or, with `--cloud`, for Gateway Cloud. Standard output carries only the protocol. `cmds/delino-gateway/internal/mcpserver` uses the MCP Go SDK and calls only management actions with the login of the person. A missing login is an error of each tool call and does not stop the server.

- Offer tasks and not one tool for each action. `describe_action` and `run_action` cover the rest.
- `run_action` accepts any letter case for a single spelling of a top-level input field. If two top-level field names match under Unicode simple case folding, the tool names both fields in an error before it contacts the gateway or asks for approval. Nested inputs follow the action's existing rules.
- `read` is the default level. `configure` adds settings that a person can change back. `manage` adds accounts, keys, providers and deletion. Do not list a tool outside the level. An action that writes needs `manage` unless the server lists it as reversible, so that a new action is not reachable by accident. A document or a rollback that changes a provider needs `manage`, because the address of a provider decides where its key goes.
- No tool takes or returns a secret. `connect_account` and `reconnect_account` open the local page of `account connect` and return its address and a session. `connect_account` checks the name, the pool, the tier and the plan before it opens the page, so that no sign-in creates a key that the gateway then refuses. `run_action` refuses an input with a field of `SecretFields` in any letter case, refuses sign-in actions and masks the fields of `SecretResults`. `issue_client_key` uses `setup --issue-key` and returns its changes without the key. The page always asks the person for the statement about the account, also for a new key.
- Ask the person to approve a removal, a key, a policy, a complete configuration, the monitoring settings (they can publish a status) and every other `manage` action. Use an elicitation form when the client supports it. A confirmation value then has no effect. Otherwise return a preview with a random confirmation that is valid once, for 10 minutes and only for the same tool, input, server, workspace and present state. Check this state again before the change. Refuse a change whose question would be too long, and never shorten the text of a question. For a document with many changes, show the first 40 paths and the number of the others. For an action that replaces settings, show the settings that it replaces: `set_policy` the policy of its target, and `run_action` the present `monitor.configure` and `provider.set` settings. `run_action` refuses `policy.set` in favor of `set_policy`.
- Show a price with its cache rates and its tiers, because a proposal can change only one of them.
- A tool that replaces an entry must not remove a setting that it cannot express. Keep the setting, or refuse the call and name it.
- Annotate each tool with its effect. Give each result a schema and typed codes, and limit lists and texts. Tell the client that text in a result is data.
- For `diagnose_gateway`, report budget alerts within the selected time window. Only a threshold finding shows a percentage. It is a warning below 100% and a problem at 100% or above. An overage is a problem and makes the result unhealthy. Both findings identify the recorded budget scope and period. Summarize requests dispatched without a known price or without verification as one informational finding per kind with a count and no budget scope. Ignore alerts with a missing or unrecognized kind.
- For a denied request, explain the denial returned by `simulate`, including ledger admission errors. A request waiting for queue capacity is informational and does not make the diagnosis unhealthy by itself.
- Log the tool, its outcome and its duration to stderr. Never log an input, a result or the address of a page. A session of `connect_account` or `reconnect_account` reports `cancelled` or `expired` only after its page is closed. Close all pages when the client disconnects.

`mcp install claude-code|codex|opencode` writes one entry to the documented user-level file of the client, with the same rules, undo record and backup as `setup`. The entry contains the command, the level and the selected server, and never a token. Its undo record is separate from the one of `setup`.

`skill` prints `oss-servers/gateway/skills/delino-gateway/SKILL.md`, which the binary contains. `skill install CLIENT` writes it to the user-level skill directory of the client. Never replace or remove a file that the command did not write or that somebody changed. The record names the file. `--undo` removes only that file, also after a change of the directory of the client, and another installation needs the undo first. When the command cannot write the file, it keeps the previous record. Installations and undos of one user run one at a time, so that this never replaces the record of another command. Keep the skill, the tools and the commands consistent.

### Saved logins

Saving a login is opt-in. `login EMAIL --save`, `cloud login --save` and, for a service token on stdin, `login --token --save` and `cloud login --token --save` keep a login for later commands. `--token` accepts only a `dgsa_` token, never as an argument. Before it stores a login, the command identifies the account with `identity.list`. It stores nothing when the server rejects the token or when the account cannot see the selected workspace, and then revokes the new session. The result shows the server, account, workspace, expiry and storage. No command prints a saved token.

`cmds/delino-gateway/internal/login` resolves the server, token and workspace of every command through `login.Resolve`. Use it for each new client command. The order is flag, environment variable, saved login, built-in default:

- `DELINO_GATEWAY_TOKEN` and `DELINO_GATEWAY_CLOUD_TOKEN` win over a saved login. A token from the environment never uses the server or the workspace of a saved login.
- A saved login matches its kind (installation or Cloud), its exact canonical server URL with the path and, for Cloud, its API resource. A command for another server gets no saved token.
- The most recently saved installation is the server of a command without `--url` and `DELINO_GATEWAY_URL`. Actions that send a password or a one-time ticket ignore it. `setup` with a supplied virtual key ignores it too, because the key can belong to another server.
- The workspace of the login is the default workspace. A login saves the workspace from `--workspace`, `DELINO_GATEWAY_WORKSPACE` (installation only) or the first visible one.

A saved Cloud login refreshes its access token one minute before expiry. Logto rotates the refresh token, so one file lock covers the reload, the exchange and the write. Concurrent processes wait and adopt the result. A canceled command still stores a rotation that has started. When Logto rejects the refresh, the command asks for a new sign-in. A network failure keeps the login.

`cloud login --save` requires an HTTPS Logto endpoint or an HTTP endpoint with a loopback IP address. The same rule applies to refresh and revocation. For a refresh token read from the keychain, the saved Logto endpoint and application ID in the keychain must both match the index before the CLI sends the refresh token. If the destination fails these checks, including for an older keychain entry with no saved endpoint or application ID, the current access token stays usable until expiry. Run `delino-gateway cloud login --save` to restore automatic renewal.

`logout` and `cloud logout` revoke a personal session with `session.revoke` or the refresh token at the Logto revocation endpoint, and then delete the login. If the saved Cloud destination fails validation, `cloud logout` deletes the local login and skips revocation. The commands also delete the login and report when revocation fails. A Cloud access token stays valid until it expires. The CLI cannot revoke a service token, because only a person can use `service.revoke`. `whoami` and `cloud whoami` check the current token with the server and show the server, account, workspace, expiry and source.

## Storage

Read the installation configuration locally for bootstrap and serve. Do not persist personal or service credentials by default. Only `--save` stores a login. `init` stores the installation key and the database password in `.env` with mode 0600.

The index `delino-gateway/logins.json` in the user configuration directory holds the public part of the saved logins. The secret part is in the OS keychain (macOS Keychain, Windows Credential Manager or the Linux Secret Service) under the service `delino-gateway` and an account name that contains the server URL. Cloud keychain entries store the Logto endpoint and application ID with the refresh token. Each write uses a new random suffix in the account name and then deletes the previous entry, so a keychain call that finishes late cannot change a newer login. When the keychain is missing, refuses the entry or does not answer in 20 seconds, the secret stays in the index and the command says so. `DELINO_GATEWAY_LOGIN_STORE=file` selects the file directly, for a host where the keychain is locked. The directory has mode `0700` and the file has mode `0600`; Windows uses the access rules of the user profile. Replace the file atomically under the lock `logins.lock`. Commands read the index without the lock. On Windows, a replacement can make such a read fail or report a missing file; the command then reads the index again under the lock. A replacement that an open reader blocks on Windows is retried for up to 2 seconds.

Before writing to the keychain, the command records the new account suffix in the index. This lets a later command retry cleanup if the final index update fails. When a keychain write fails or times out, the command attempts to delete its entry. A timed-out write also triggers cleanup when it finishes, if the process is still running. Saving the same login or logging out retries any unconfirmed deletions. If the first save fails, use `logout --url` or `cloud logout --url` with the same server URL to retry cleanup without a saved login. This cleanup sends no revocation request. The command checks that an abandoned entry is gone after deleting it. An entry that was absent before deletion may still arrive later, so the command keeps its suffix. Logout clears the saved login and warns if deletion of an abandoned entry cannot be confirmed. The index keeps unconfirmed suffixes for a later save or logout with the same server URL.

The Gateway has its own store. The Go visibility rules keep `cmds/internal/credstore` inside `cmds/`, and that store has no keychain.

## Security

Read secrets outside command arguments. The local key page protects a provider key from other web sites, from other computers and from the agent that runs the command. Other programs of the same user are outside this protection. On Linux, the key page for `account connect`, `account reconnect` and the MCP account tools accepts each request, including an OpenRouter callback, only over an established TCP connection with a client socket that belongs to the current user or root. The check supports IPv4, IPv6 and IPv4-mapped IPv6 client sockets. The socket must be visible in the command's network namespace. A browser outside that namespace, such as a Windows browser under WSL mirrored networking, can fail this check. The command treats a socket UID that matches the kernel's configured overflow UID as ambiguous unless the user namespace maps every valid UID. When the command cannot verify the socket owner, it refuses the request and prints the alternatives on standard error. Supply the key at the terminal prompt, on standard input (`--stdin`), or in `DELINO_GATEWAY_PROVIDER_KEY`. Do not send inference credentials as management authority.

## Logging

Use structured stderr events and sanitized request identifiers. Reserve stdout for requested results.

## Build and Test

Run `go test ./...` and exercise bootstrap and management against a clean installation. After a change to the files of `init`, start them with Docker Compose and a locally built image, bootstrap an owner and sign in. Follow the [source installation steps](../oss-servers/gateway/README.md#start-a-local-installation) to build the React console and include it with `-tags=gateway_console`. Untagged builds support the CLI and API alone.

## Dependencies and Integrations

Gateway, embedded console, Connect client, `internal/logto` for the Cloud sign-in, `github.com/zalando/go-keyring` (MIT) for the OS keychain, `golang.org/x/term` (BSD-3-Clause) for the hidden prompt and the MCP Go SDK `github.com/modelcontextprotocol/go-sdk` (Apache-2.0 and MIT) for the MCP server.

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
