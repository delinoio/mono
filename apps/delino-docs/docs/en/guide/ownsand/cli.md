# Command-line tool

Use `delino ownsand` to create and work with sandboxes from a terminal, a script or a CI job.

## Install {#install}

1. Download the file for your system, and `SHA256SUMS`, from the newest [Delino CLI release](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true).

   | System  | Files                                                  |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. Compare the hash of the file with its entry in `SHA256SUMS`. On Linux, run `sha256sum --check --ignore-missing SHA256SUMS`. On macOS, run `shasum -a 256 <file>`.
3. Put the file on your `PATH` with the name `delino`. On Linux and macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. Run `delino ownsand help`. It prints the list of commands.

The same file also contains the [SandRun](/guide/sandrun/cli), [SandCrew](/guide/sandcrew) and [SandFlow](/guide/sandflow) commands, as well as shared commands such as `delino mcp`, `delino whoami` and `delino version`. The CLI does not update itself. To update it, install the newer file.

## Sign in {#sign-in}

The CLI uses an organization or personal [API key](/guide/ownsand/organizations#api-keys):

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

The last command shows the devices of the organization. In PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

Some commands need a signed-in user and reject API keys with `permission_denied`. The tables below mark them with **user**. The CLI has the command `delino login` for this, but it needs the settings `DELINO_LOGTO_ENDPOINT` and `DELINO_LOGTO_APP_ID`, and Delino does not publish values for them in this version. Use the console for these tasks.

## Commands {#commands}

Each command accepts `--help`. Use the full IDs that the CLI and the console show.

### Sandboxes and files

| Command                                                 | Flags                                                                             |
| ------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | See [Create options](/guide/ownsand/sandboxes#options). `--wait` (default `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`           |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                   |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                   |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                   |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                   |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                         |
| `delino ownsand file read <sandbox-id> <path>`          | `--to` (default: standard output)                                                 |
| `delino ownsand file write <sandbox-id> <path>`         | `--from` (default: standard input), `--mode` (default `0644`)                     |

`--state` of `sandbox list` is `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` or `unreachable`. [Commands and files](/guide/ownsand/commands-and-files) explains `exec` and `file`.

### Warm pools

| Command                                     | Flags                                                                                                                                                            |
| ------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand pool create`                | `--name` (required), `--target-count` (`0` to `50`, required), and [Create options](/guide/ownsand/sandboxes#options) except `--priority` and `--max-queue-wait` |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                                    |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                                  |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                                      |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                                  |

### Snapshots and templates

| Command                                        | Flags                                                  |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot` (required), `--name` (required)           |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### Devices

| Command                                             | Access  | Flags                                                                                                                                              |
| --------------------------------------------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | API key | `--state` (`online`, `offline` or `removed`), `--page-size`, `--page-token`                                                                        |
| `delino ownsand device get <device-id>`             | API key |                                                                                                                                                    |
| `delino ownsand device set-limits <device-id>`      | user    | `--vcpu`, `--memory` (MiB) and `--disk` (GiB) are required. `--vcpu-overcommit` (100 to 400 in steps of 25) keeps its current value if you omit it |
| `delino ownsand device remove <device-id>`          | user    |                                                                                                                                                    |
| `delino ownsand enrollment-token create`            | user    | `--ttl` (default `1h`, at most `24h`)                                                                                                              |
| `delino ownsand enrollment-token list`              | user    | `--page-size`, `--page-token`                                                                                                                      |
| `delino ownsand enrollment-token revoke <token-id>` | user    |                                                                                                                                                    |
| `delino ownsand agent-version get`                  | API key |                                                                                                                                                    |
| `delino ownsand agent-version set`                  | user    | `--mode` (`follow-default`, `pin` or `hold`), `--version` (only with `pin`)                                                                        |

`device get --output json` shows the hypervisor checks of a device with their details.

### Organization

Manage team members in [Delino Console](https://console.delino.io) under **Settings** → **Members**. Only the owner can appoint admins or transfer ownership. An admin can remove ordinary members. The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

| Command                                                        | Access  | Flags                                                                      |
| -------------------------------------------------------------- | ------- | -------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | API key | With an API key, it does not show the balance or usage                     |
| `delino ownsand org list`                                      | user    | `--page-size`, `--page-token`                                              |
| `delino ownsand org get`                                       | user    |                                                                            |
| `delino ownsand api-key create`                                | user    | `--name` (required). Organization API keys only (owner or admin)           |
| `delino ownsand api-key list`                                  | user    | `--page-size`, `--page-token`. Organization API keys only (owner or admin) |
| `delino ownsand api-key revoke <api-key-id>`                   | user    | Organization API keys only (owner or admin)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |         | Shared CLI commands; see [Sign in](#sign-in)                               |

The `api-key` subcommands manage organization API keys only. Use the console to manage personal API keys.

**Warning:** The commands `delete`, `remove` and `revoke` do not ask for confirmation.

## Global flags and variables {#global-flags}

| Flag                  | Variable            | Default                         | Meaning                                                                                                           |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | none                            | API key. There is no flag for it                                                                                  |
| `--org <id>`          | `OWNSAND_ORG`       | none                            | Organization ID                                                                                                   |
| `--output text\|json` |                     | `text`                          | Output format                                                                                                     |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` or `relay`. See [Direct connection and relay](/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | off                             | Write diagnostic lines to standard error                                                                          |
| `--no-color`          | `NO_COLOR`          | color is on                     | Turn off color                                                                                                    |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Address of the OwnSand API                                                                                        |

A flag takes priority over its variable. The diagnostic lines from `--verbose` contain no credentials, commands, output or file contents.

## Output in scripts {#scripts}

- With `--output json`, the CLI writes one JSON object. The exception is `sandbox exec`, which [writes one JSON object per line](/guide/ownsand/commands-and-files#run-a-command) for each event, with the result (`exited`, `failed`, `sandbox_ended` or `data_path_error`) on the last line. Field names have the form `sandbox_id`, states have the form `SANDBOX_STATE_RUNNING`, and large integers such as `memory_mib` are strings.
- Lists have at most 50 entries, or up to 200 with `--page-size`. If there are more, the JSON has the field `next_page_token`. In the text format, the CLI prints `More results: pass --page-token <token>`. Pass this value to `--page-token`.
- Results go to standard output. Messages and errors go to standard error.

This example deletes all running sandboxes with the label `owner=ci` on the first page of the list:

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### Exit status

| Status | Meaning                                                              |
| ------ | -------------------------------------------------------------------- |
| `0`    | Success                                                              |
| `1`    | The operation failed. The message on standard error gives the reason |
| `2`    | Invalid command or flag. The CLI sent no request                     |
| `130`  | You pressed Ctrl+C                                                   |

`sandbox exec` has [its own exit status](/guide/ownsand/commands-and-files#exit-status).

## Next steps

- [Sandboxes](/guide/ownsand/sandboxes): create options and states.
- [Troubleshooting](/guide/ownsand/troubleshooting): error messages.
