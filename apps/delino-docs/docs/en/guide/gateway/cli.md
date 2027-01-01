# Command reference

`delino-gateway` is the server and the management tool in one executable. `init` and the `ExpiresAt` field of `service.create` were added in version 0.3.0. These features require version 0.4.0 or later: `setup`, `whoami`, `logout`, the options `--save` and `--token`, the price review actions, and the fields `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`. `actions` and the account and pool actions require version 0.5.0 or later. `account` and `skill` require version 0.6.0 or later. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` requires version 0.7.0 or later.

## Commands

| Command                                                                | Function                                                                                             |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | Starts the server. It reads the [settings](/guide/gateway/settings).                                 |
| `delino-gateway bootstrap <email>`                                     | Creates the owner of a new installation, once. It connects directly to the database.                 |
| `delino-gateway init [<directory>]`                                    | Writes a [Docker Compose installation](/guide/gateway/docker-compose).                               |
| `delino-gateway login <email>`                                         | Signs in, and prints a personal session.                                                             |
| `delino-gateway whoami`                                                | Checks the [saved login](#saved-login), and shows its account and workspace.                         |
| `delino-gateway logout`                                                | Ends the session, and deletes the saved login.                                                       |
| `delino-gateway rpc <action> [--input <file>]`                         | Runs one [management action](#actions).                                                              |
| `delino-gateway actions [<action>]`                                    | Lists the management actions, or shows the input schema and an example of one action.                |
| `delino-gateway setup <client> --model <alias>`                        | Configures [Claude Code, Codex or OpenCode](/guide/gateway/applications#coding-agents) for an alias. |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | Connects one of [your own accounts](/guide/gateway/account-pools#connect).                           |
| `delino-gateway account list`                                          | Lists the accounts with their status and the next step.                                              |
| `delino-gateway account status [<name>]`                               | Shows the plan, the usage windows and all next steps.                                                |
| `delino-gateway account reconnect <name>`                              | Replaces the key of an account.                                                                      |
| `delino-gateway account remove <name>`                                 | Deletes an account from the gateway.                                                                 |
| `delino-gateway account help`                                          | Prints all options of the `account` commands.                                                        |
| `delino mcp [--allow <level>]`                                         | Runs the [MCP server](/guide/gateway/ai-agents) for an AI agent.                                     |
| `delino mcp install <client>`                                          | Registers the MCP server in Claude Code, Codex or OpenCode.                                          |
| `delino-gateway skill`                                                 | Prints the [agent skill](/guide/gateway/ai-agents#skill).                                            |
| `delino-gateway skill install <client>`                                | Installs the agent skill for one client.                                                             |
| `delino-gateway cloud login`                                           | Signs in to [Gateway Cloud](/guide/gateway/cloud), and prints an access token.                       |
| `delino-gateway cloud whoami`                                          | Checks the saved login of Gateway Cloud.                                                             |
| `delino-gateway cloud logout`                                          | Revokes and deletes the saved login of Gateway Cloud.                                                |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Runs a management action in Gateway Cloud.                                                           |
| `delino-gateway cloud register <name>`                                 | Registers an installation for Hybrid.                                                                |
| `delino-gateway cloud list`                                            | Lists your installations.                                                                            |
| `delino-gateway cloud get <id> [<before-unix>]`                        | Shows the policy, the status and the usage of an installation.                                       |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | Publishes a policy.                                                                                  |
| `delino-gateway cloud rotate <id>`                                     | Replaces the credentials of an installation.                                                         |
| `delino-gateway cloud revoke <id>`                                     | Ends a registration permanently.                                                                     |
| `delino-gateway version`                                               | Prints the version.                                                                                  |
| `delino-gateway help`                                                  | Prints the list of commands.                                                                         |

After a `delino-gateway` command, `-h`, `--help` and `--version` only print the help or the version, and the command does not run. `delino mcp` supports `-h` and `--help`, but not `--version`.

`<client>` is `claude-code`, `codex` or `opencode`. For Gateway Cloud, add `--cloud` to `setup`, `account`, `delino mcp` and `delino mcp install`.

## Options

| Option             | Default                                                                    | Meaning                                                                                                                                                                            |
| ------------------ | -------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                       | File with one JSON object of up to 64 MiB. `-` reads standard input. Only for `rpc`, `cloud rpc` and `cloud publish`. The gateway also limits the [request](#api) that carries it. |
| `--save`           | Off                                                                        | Saves the login. Only for `login` and `cloud login`.                                                                                                                               |
| `--token`          | Off                                                                        | Reads a service account token from standard input. Only for `login` and `cloud login`, with `--save`.                                                                              |
| `--cloud`          | Off                                                                        | Uses Gateway Cloud and its login. Only for `setup`, `account`, `delino mcp` and `delino mcp install`.                                                                              |
| `--dry-run`        | Off                                                                        | Shows the changes without writing anything. Only for `init`, `setup`, `delino mcp install` and `skill install`.                                                                    |
| `--undo`           | Off                                                                        | Restores the previous state. Only for `setup`, `delino mcp install` and `skill install`.                                                                                           |
| `--json`           | Off                                                                        | Prints the result, and errors, as JSON. Only for `delino-gateway` commands; `delino mcp install` uses `--output json`, and `delino mcp` does not support JSON output.              |
| `--url <url>`      | `DELINO_GATEWAY_URL`, the saved login's server, or `http://127.0.0.1:8080` | Address of the gateway. For `cloud` commands and with `--cloud`, the default is `https://gateway.api.delino.io`.                                                                   |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`, or the saved login's workspace                 | Workspace for the action. The `cloud` commands do not use the variable.                                                                                                            |

The address must use HTTPS. HTTP works only with a loopback IP address, such as `127.0.0.1`. The name `localhost` is not accepted.

## Environment variables

| Variable                               | Meaning                                                                                                                                                            |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_URL`                   | Address of your installation for `login`, `rpc` and the other management commands.                                                                                 |
| `DELINO_GATEWAY_TOKEN`                 | Personal session or service account token for commands such as `rpc`, `actions`, `account` and `delino mcp`. Without it, they use the [saved login](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`             | Workspace ID for these commands.                                                                                                                                   |
| `DELINO_GATEWAY_PASSWORD`              | Password for `bootstrap` and `login`. If it is not set, pipe the password.                                                                                         |
| `DELINO_GATEWAY_KEY`                   | Virtual key for `setup`.                                                                                                                                           |
| `DELINO_GATEWAY_PROVIDER_KEY`          | Provider key for `account connect` and `account reconnect`.                                                                                                        |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | Access token or service token for the `cloud` commands and for `--cloud`.                                                                                          |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | ID of your organization in Gateway Cloud. The CLI sends it with requests to Gateway Cloud.                                                                         |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | Sign-in endpoint for `cloud login`.                                                                                                                                |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | Application ID for `cloud login`.                                                                                                                                  |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain` (default) or `file`. Where a [saved login](#saved-login) is stored.                                                                                     |
| `NO_COLOR`                             | Any value turns off color in errors.                                                                                                                               |

The command never asks for a password in the terminal. It stores a login only with `--save`.

## Save a login {#saved-login}

With `--save`, later commands use the login, its server and its workspace without environment variables:

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

A personal session ends after 12 hours. For an AI agent or another program, save a [service account](/guide/gateway/access#service-accounts) token. The command reads the token from standard input:

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- The CLI keeps the login in the operating system's keychain. If no usable keychain is available, it writes the token unencrypted to `delino-gateway/logins.json` in your configuration directory, for example `~/.config`, and tells you. Only your user can read the file.
- On a computer where the keychain is locked, for example for a scheduled job, set `DELINO_GATEWAY_LOGIN_STORE=file` when you sign in.
- The CLI sends the token only to the URL that you saved it for. `DELINO_GATEWAY_TOKEN` takes precedence over a saved login.
- `whoami` checks the login, and shows the server, the account, the workspace and the expiration date. It never shows a token.
- `logout` ends the session on the server and deletes the saved login. It does not revoke a service account token.
- `cloud login`, `cloud whoami` and `cloud logout` do the same for [Gateway Cloud](/guide/gateway/cloud#sign-in).

## Keep a session in the terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

The session expires after 12 hours. `login` selects your first workspace. To list all your workspaces, use `delino-gateway rpc identity.list`. For programs, use a [service account](/guide/gateway/access#service-accounts) token.

## Output and exit status

- Results go to standard output, and errors to standard error.
- Without `--json`, the output starts with the operation's `Request ID` and shows one field per line. An empty list prints `No results.`
- If the input is incorrect, the error contains a `message`, the `field` and often a `hint`. The `field` is a path in the input, such as `/Routes/0/Provider`.
- The exit status is 0 for success and 1 for any error.
- Each call has a time limit of two minutes. The command never repeats a call.

If the connection breaks during a change, read the current state or the [audit log](/guide/gateway/access#audit) before you send the change again.

## Management actions {#actions}

Send the fields as one JSON object. Field names start with a capital letter. A list action returns all of the workspace's entries, without pagination.

The **Permission** column shows the [permission](/guide/gateway/access#roles) required in the workspace.

The gateway can describe its own actions. Both commands use your [saved login](#saved-login) or `DELINO_GATEWAY_TOKEN`. The first command lists all actions with their permissions, and the second shows the input schema and an example of one action:

```bash
delino-gateway actions
delino-gateway actions alias.set
```

With `--json`, the description also shows which fields carry a secret and whether the action is available and destructive.

### Providers and models

| Action              | Permission    | Input                                                                                                                                                                                          |
| ------------------- | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                        |
| `provider.list`     | `view`        | None                                                                                                                                                                                           |
| `provider.set`      | `manage_keys` | [Provider fields](/guide/gateway/providers#fields), `CreateOnly`                                                                                                                               |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                         |
| `credential.list`   | `view`        | None                                                                                                                                                                                           |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` or `Ref`, and [restrictions](/guide/gateway/providers#restrict). For [your own account](/guide/gateway/account-pools#plan) also `OwnAccount`, `Plan`, `ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                         |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` or `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                        |
| `account.usage`     | `view`        | None                                                                                                                                                                                           |
| `pool.list`         | `view`        | None                                                                                                                                                                                           |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                        |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                         |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                              |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                     |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                     |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                     |
| `model.review`      | `view`        | `Provider`, `All`. Lists the [price changes](/guide/gateway/providers#price-review) awaiting review                                                                                            |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision`: `accept` or `keep`                                                                                                                                   |
| `model.compare`     | `view`        | `Models`: list of 2 to 32 objects with `Provider` and `ID`                                                                                                                                     |
| `model.retirements` | `view`        | `Days` from 0 to 3650, `Provider`                                                                                                                                                              |

### Aliases, policies and configuration

| Action                 | Permission                 | Input                                                                                                             |
| ---------------------- | -------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                     | None                                                                                                              |
| `alias.set`            | `manage`                   | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                                |
| `alias.delete`         | `manage`                   | `Name`                                                                                                            |
| `simulate`, `estimate` | `use`                      | `Key`, `Model`, `Text` or `Body`, and `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                     | `Key`, `Customer`                                                                                                 |
| `policy.set`           | `manage`                   | `Key` or `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                                 |
| `config.get`           | `view`                     | None                                                                                                              |
| `config.preview`       | `manage`                   | `YAML`                                                                                                            |
| `config.apply`         | `manage` and `manage_keys` | `YAML`, `Confirmation`                                                                                            |
| `config.history`       | `view`                     | None                                                                                                              |
| `config.rollback`      | `manage` and `manage_keys` | `Version`, `Confirmation`                                                                                         |
| `config.import`        | `manage`                   | `YAML`                                                                                                            |
| `cache.invalidate`     | `manage`                   | None                                                                                                              |
| `backup.create`        | `view` and `manage_keys`   | `Password`                                                                                                        |
| `backup.restore`       | `manage` and `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                         |

### Virtual keys and runs

| Action                    | Permission         | Input                                                                                 |
| ------------------------- | ------------------ | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`             | None                                                                                  |
| `key.issue`               | `manage` and `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`           | `KeyID`, and the fields to change                                                     |
| `key.rotate`              | `manage` and `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage` and `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`           | `KeyID`                                                                               |
| `key.derive`              | `manage` and `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID`, and the limits of `key.issue`                  |
| `key.revoke`              | `manage`           | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`              | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`             | None                                                                                  |
| `run.get`                 | `view`             | `RunID`                                                                               |
| `tool.record`             | `use`              | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`           | `RunID`                                                                               |

### Requests, usage and monitoring

| Action                                       | Permission | Input                                                             |
| -------------------------------------------- | ---------- | ----------------------------------------------------------------- |
| `request.list`                               | `view`     | None                                                              |
| `request.get`                                | `view`     | `ID`                                                              |
| `playground`                                 | `use`      | `Token`, `Models`, `Text`, `Confirm`                              |
| `shadow.compare`                             | `view`     | `From`, `To`                                                      |
| `video.cancel`                               | `manage`   | `ID`, `Key`, `RunID`                                              |
| `usage.get`, `usage.list`                    | `view`     | `From`, `To`, `GroupBy` and [filters](/guide/gateway/usage#group) |
| `usage.reconcile`                            | `manage`   | `ID`, `ChargeUSD`, `Input`, `Output`                              |
| `billing.get`                                | `view`     | `Account`, `Provider`, `From`, `To`, `Currency`                   |
| `billing.set`                                | `manage`   | The fields of `billing.get`, and `MicroUSD`                       |
| `budget.alerts`, `status.get`, `monitor.get` | `view`     | None                                                              |
| `monitor.configure`                          | `manage`   | `Rules`, `Publish`                                                |
| `monitor.replay`                             | `manage`   | `ID`                                                              |
| `audit.list`                                 | `manage`   | None. Without a workspace, only for the installation owner.       |

### Accounts and access

These actions do not need a workspace. The gateway checks your role on the organization or team in the input.

| Action                          | Who can use it                   | Input                                               |
| ------------------------------- | -------------------------------- | --------------------------------------------------- |
| `login`                         | Anyone                           | `Email`, `Password`                                 |
| `accept`, `reset`               | A person with the one-time token | `Token`, `Password`                                 |
| `oidc.login`                    | A person with a linked account   | `Token`                                             |
| `oidc.link`                     | Your account                     | `Token`                                             |
| `identity.list`, `session.list` | Your account                     | None                                                |
| `action.describe`               | Anyone who is signed in          | `Action`                                            |
| `session.revoke`                | Your account                     | `ID`                                                |
| `organization.create`           | Installation owner               | `Name`                                              |
| `team.create`                   | `manage` on the organization     | `Name`, `Organization`                              |
| `workspace.create`              | `manage` on the team             | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` on the scope      | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` on the scope      | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` on the scope      | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` on both teams     | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` on the scope      | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | The creator, or `manage_roles`   | `ID`                                                |
| `recover`                       | Installation owner               | `User`                                              |
| `hybrid.status`                 | Installation owner               | None                                                |
| `hybrid.replay`                 | Installation owner               | `ID`                                                |

A service account can use `identity.list` and `action.describe`, but not the other actions in this table.

## Call the management API directly {#api}

The console and the CLI use the same API. A program can call it with HTTP and JSON:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` is the input object as a JSON string. A message can have up to 16 MiB. A `backup.restore` message can have up to 64 MiB if it is uncompressed and comes from a signed-in caller.
- A successful response contains `requestId` and `resultJson`. Decode `resultJson` as JSON.
- An error has a [Connect](https://connectrpc.com/docs/protocol/#error-codes) code in `code`, and the gateway code in `message`. The `X-Request-ID` header contains the request ID.
- For incorrect input, the error details contain a text, the `field` and often a `hint`.

| `code`                | `message`                 | Meaning                                                                     |
| --------------------- | ------------------------- | --------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Unknown action or field, or a value that is not allowed.                    |
| `unauthenticated`     | `authentication_required` | The token is missing, wrong or expired.                                     |
| `permission_denied`   | `permission_denied`       | The role does not allow the action, or the object belongs to another scope. |
| `already_exists`      | `conflict`                | The object exists, or its state does not allow the change.                  |
| `failed_precondition` | `preview_required`        | The confirmation does not match the current state.                          |
| `resource_exhausted`  | `request_too_large`       | The request is larger than its size limit. Nothing changed.                 |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` cannot return an archive that fits the size limits.         |
| `resource_exhausted`  | `rate_limited`            | Too many password, invitation or recovery attempts. Wait for `Retry-After`. |
| `not_found`           | `resource_unavailable`    | The object does not exist.                                                  |
| `unavailable`         | `provider_unavailable`    | The provider's model list could not be read.                                |
| `unavailable`         | `state_unavailable`       | The database is not available. The change may have been saved.              |
