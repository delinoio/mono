# Command reference

`delino-gateway` is the server and the management tool in one executable. `init` and the field `ExpiresAt` of `service.create` are in version 0.3.0. These functions need version 0.4.0 or later: `setup`, `whoami`, `logout`, the options `--save` and `--token`, the actions for price reviews, and the fields `CachedUSD`, `CacheWriteUSD`, `Tiers` and `Clear`. These functions need a version after 0.4.0: `account`, `mcp`, `skill`, `actions`, and the actions for accounts and pools.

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
| `delino-gateway mcp [--allow <level>]`                                 | Runs the [MCP server](/guide/gateway/ai-agents) for an AI agent.                                     |
| `delino-gateway mcp install <client>`                                  | Registers the MCP server in Claude Code, Codex or OpenCode.                                          |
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

`-h`, `--help` and `--version` after a command only print the help or the version. The command does not run.

`<client>` is `claude-code`, `codex` or `opencode`. For Gateway Cloud, add `--cloud` to `setup`, `account`, `mcp` and `mcp install`.

## Options

| Option             | Default                                                                         | Meaning                                                                                                               |
| ------------------ | ------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `--input <file>`   | `{}`                                                                            | File with one JSON object of up to 32 MiB. `-` reads standard input. Only for `rpc`, `cloud rpc` and `cloud publish`. |
| `--save`           | Off                                                                             | Saves the login. Only for `login` and `cloud login`.                                                                  |
| `--token`          | Off                                                                             | Reads the token of a service account from standard input. Only for `login` and `cloud login`, with `--save`.          |
| `--cloud`          | Off                                                                             | Uses Gateway Cloud and its login. Only for `setup`, `account`, `mcp` and `mcp install`.                               |
| `--dry-run`        | Off                                                                             | Shows the changes, and writes nothing. Only for `init`, `setup`, `mcp install` and `skill install`.                   |
| `--undo`           | Off                                                                             | Restores the previous state. Only for `setup`, `mcp install` and `skill install`.                                     |
| `--json`           | Off                                                                             | Prints the result, and errors, as JSON.                                                                               |
| `--url <url>`      | `DELINO_GATEWAY_URL`, the server of the saved login, or `http://127.0.0.1:8080` | Address of the gateway. For `cloud` commands and with `--cloud`, the default is `https://gateway.api.delino.io`.      |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE`, or the workspace of the saved login                 | Workspace of the action. The `cloud` commands do not use the variable.                                                |

The address must use HTTPS. HTTP works only with a loopback IP address, such as `127.0.0.1`. The name `localhost` is refused.

## Environment variables

| Variable                        | Meaning                                                                                                                         |
| ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `DELINO_GATEWAY_URL`            | Address of the gateway for `login` and `rpc`.                                                                                   |
| `DELINO_GATEWAY_TOKEN`          | Token of a personal session or a service account for `rpc` and `actions`. Without it, they use the [saved login](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`      | Workspace ID for `rpc`.                                                                                                         |
| `DELINO_GATEWAY_PASSWORD`       | Password for `bootstrap` and `login`. If it is not set, pipe the password.                                                      |
| `DELINO_GATEWAY_KEY`            | Virtual key for `setup`.                                                                                                        |
| `DELINO_GATEWAY_PROVIDER_KEY`   | Provider key for `account connect` and `account reconnect`.                                                                     |
| `DELINO_GATEWAY_CLOUD_TOKEN`    | Access token for the `cloud` commands.                                                                                          |
| `DELINO_GATEWAY_LOGTO_ENDPOINT` | Sign-in endpoint for `cloud login`.                                                                                             |
| `DELINO_GATEWAY_LOGTO_APP_ID`   | Application ID for `cloud login`.                                                                                               |
| `DELINO_GATEWAY_LOGIN_STORE`    | `keychain` (default) or `file`. Place for a [saved login](#saved-login).                                                        |
| `NO_COLOR`                      | Any value turns off the color of errors.                                                                                        |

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

A personal session ends after 12 hours. For an AI agent or another program, save the token of a [service account](/guide/gateway/access#service-accounts). The command reads the token from standard input:

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- The CLI keeps the login in the keychain of the operating system. Without a usable keychain, it writes the token without encryption to `delino-gateway/logins.json` in your configuration directory, for example `~/.config`, and tells you. Only your user can read the file.
- On a computer where the keychain is locked, for example for a scheduled job, set `DELINO_GATEWAY_LOGIN_STORE=file` when you sign in.
- The CLI sends the token only to the URL for which you saved it. `DELINO_GATEWAY_TOKEN` has priority over a saved login.
- `whoami` checks the login, and shows the server, the account, the workspace and the end date. It never shows a token.
- `logout` ends the session on the server and deletes the saved login. It does not revoke the token of a service account.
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

The session expires after 12 hours. `login` selects your first workspace. To list all your workspaces, use `delino-gateway rpc identity.list`. For programs, use the token of a [service account](/guide/gateway/access#service-accounts).

## Output and exit status

- Results go to standard output, and errors to standard error.
- Without `--json`, the output starts with the `Request ID` of the operation and shows one field on each line. An empty list prints `No results.`
- If an input is incorrect, the error contains a `message`, the `field` and often a `hint`. The field is a path in the input, such as `/Routes/0/Provider`.
- The exit status is 0 for success and 1 for each error.
- Each call has a time limit of two minutes. The command never repeats a call.

If the connection breaks during a change, read the current state or the [audit log](/guide/gateway/access#audit) before you send the change again.

## Management actions {#actions}

Send the fields as one JSON object. The names of the fields start with a capital letter. A list action returns all entries of the workspace. There is no pagination.

The column **Permission** is the necessary [permission](/guide/gateway/access#roles) in the workspace.

The gateway describes its actions itself. Both commands use your [saved login](#saved-login) or `DELINO_GATEWAY_TOKEN`. The first command lists all actions with the permission, and the second command shows the input schema and an example of one action:

```bash
delino-gateway actions
delino-gateway actions alias.set
```

With `--json`, the description also shows the fields that carry a secret, and whether an action is available and destructive.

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
| `model.review`      | `view`        | `Provider`, `All`. Lists the [price changes](/guide/gateway/providers#price-review) that wait                                                                                                  |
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
| `backup.create`        | `manage_keys`              | `Password`                                                                                                        |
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

These actions need no workspace. The gateway checks your role on the organization or the team in the input.

| Action                          | Who can use it                   | Input                                               |
| ------------------------------- | -------------------------------- | --------------------------------------------------- |
| `login`                         | Everybody                        | `Email`, `Password`                                 |
| `accept`, `reset`               | A person with the one-time token | `Token`, `Password`                                 |
| `oidc.login`                    | A person with a linked account   | `Token`                                             |
| `oidc.link`                     | Your account                     | `Token`                                             |
| `identity.list`, `session.list` | Your account                     | None                                                |
| `action.describe`               | Everybody who is signed in       | `Action`                                            |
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

A service account can use `identity.list` and `action.describe`, but not the other actions of this table.

## Call the management API directly {#api}

The console and the CLI use the same API. A program can call it with HTTP and JSON:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` is the input object as a JSON string. A message can have up to 16 MiB.
- A successful response contains `requestId` and `resultJson`. Decode `resultJson` as JSON.
- An error has a [Connect](https://connectrpc.com/docs/protocol/#error-codes) code in `code`, and the gateway code in `message`. The `X-Request-ID` header has the request ID.
- For an incorrect input, the error details contain a text, the `field` and often a `hint`.

| `code`                | `message`                 | Meaning                                                                      |
| --------------------- | ------------------------- | ---------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Unknown action or field, or a value that is not permitted.                   |
| `unauthenticated`     | `authentication_required` | The token is missing, wrong or expired.                                      |
| `permission_denied`   | `permission_denied`       | The role does not permit the action, or the object belongs to another scope. |
| `already_exists`      | `conflict`                | The object exists, or its state does not permit the change.                  |
| `failed_precondition` | `preview_required`        | The confirmation does not match the current state.                           |
| `not_found`           | `resource_unavailable`    | The object does not exist.                                                   |
| `unavailable`         | `provider_unavailable`    | The model list of the provider could not be read.                            |
| `unavailable`         | `state_unavailable`       | The database is not available. The change was possibly saved.                |
