# Command-line tool

Use `ownsand` to create and work with sandboxes from a terminal, a script or a CI job.

## Install {#install}

1. Download the file for your system, and `SHA256SUMS`, from the newest [OwnSand CLI release](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true).

   | System  | Files                                                    |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. Compare the hash of the file with its entry in `SHA256SUMS`. On Linux, run `sha256sum --check --ignore-missing SHA256SUMS`. On macOS, run `shasum -a 256 <file>`.
3. Put the file on your `PATH` with the name `ownsand`. On Linux and macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. Run `ownsand help`. It prints the list of commands.

The CLI does not update itself, and it has no command that prints its version. To update it, install the newer file.

## Sign in {#sign-in}

The CLI uses an [API key](/guide/ownsand/organizations#api-keys) of the organization:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

The last command shows the devices of the organization. In PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

Some commands need a signed-in user and reject API keys with `permission_denied`. The tables below mark them with **user**. The CLI has the command `ownsand login` for this, but it needs the settings `OWNSAND_LOGTO_ENDPOINT` and `OWNSAND_LOGTO_APP_ID`, and Delino does not publish values for them in this version. Use the console for these tasks.

## Commands {#commands}

Each command accepts `--help`. Use the full IDs that the CLI and the console show.

### Sandboxes and files

| Command                                          | Flags                                                                             |
| ------------------------------------------------ | --------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | See [Create options](/guide/ownsand/sandboxes#options). `--wait` (default `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`           |
| `ownsand sandbox get <sandbox-id>`               |                                                                                   |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                   |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                   |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                   |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                         |
| `ownsand file read <sandbox-id> <path>`          | `--to` (default: standard output)                                                 |
| `ownsand file write <sandbox-id> <path>`         | `--from` (default: standard input), `--mode` (default `0644`)                     |

`--state` of `sandbox list` is `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` or `unreachable`. [Commands and files](/guide/ownsand/commands-and-files) explains `exec` and `file`.

### Snapshots and templates

| Command                                 | Flags                                                  |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot` (required), `--name` (required)           |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### Devices

| Command                                      | Access  | Flags                                                                                                                                              |
| -------------------------------------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | API key | `--state` (`online`, `offline` or `removed`), `--page-size`, `--page-token`                                                                        |
| `ownsand device get <device-id>`             | API key |                                                                                                                                                    |
| `ownsand device set-limits <device-id>`      | user    | `--vcpu`, `--memory` (MiB) and `--disk` (GiB) are required. `--vcpu-overcommit` (100 to 400 in steps of 25) keeps its current value if you omit it |
| `ownsand device remove <device-id>`          | user    |                                                                                                                                                    |
| `ownsand enrollment-token create`            | user    | `--ttl` (default `1h`, at most `24h`)                                                                                                              |
| `ownsand enrollment-token list`              | user    | `--page-size`, `--page-token`                                                                                                                      |
| `ownsand enrollment-token revoke <token-id>` | user    |                                                                                                                                                    |
| `ownsand agent-version get`                  | API key |                                                                                                                                                    |
| `ownsand agent-version set`                  | user    | `--mode` (`follow-default`, `pin` or `hold`), `--version` (only with `pin`)                                                                        |

`device get --format json` shows the hypervisor checks of a device with their details.

### Organization

| Command                                            | Access  | Flags                                                  |
| -------------------------------------------------- | ------- | ------------------------------------------------------ |
| `ownsand billing status`                           | API key | With an API key, it does not show the balance or usage |
| `ownsand org list`                                 | user    | `--page-size`, `--page-token`                          |
| `ownsand org create`                               | user    | `--name` (required)                                    |
| `ownsand org get`                                  | user    |                                                        |
| `ownsand org transfer <user-id>`                   | user    |                                                        |
| `ownsand org delete`                               | user    |                                                        |
| `ownsand member list`                              | user    | `--page-size`, `--page-token`                          |
| `ownsand member invite`                            | user    | `--role` (`member` or `admin`, default `member`)       |
| `ownsand member invitations`                       | user    | `--page-size`, `--page-token`                          |
| `ownsand member revoke-invitation <invitation-id>` | user    |                                                        |
| `ownsand member accept`                            | user    | `--secret-file` (default: standard input)              |
| `ownsand member set-role <user-id>`                | user    | `--role` (required)                                    |
| `ownsand member remove <user-id>`                  | user    |                                                        |
| `ownsand api-key create`                           | user    | `--name` (required)                                    |
| `ownsand api-key list`                             | user    | `--page-size`, `--page-token`                          |
| `ownsand api-key revoke <api-key-id>`              | user    |                                                        |
| `ownsand login`, `ownsand logout`                  |         | See [Sign in](#sign-in)                                |

**Warning:** The commands `delete`, `remove` and `revoke` do not ask for confirmation.

## Global flags and variables {#global-flags}

| Flag                  | Variable            | Default                         | Meaning                                                                                                           |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | none                            | API key. There is no flag for it                                                                                  |
| `--org <id>`          | `OWNSAND_ORG`       | none                            | Organization ID                                                                                                   |
| `--format text\|json` |                     | `text`                          | Output format                                                                                                     |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` or `relay`. See [Direct connection and relay](/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | off                             | Write diagnostic lines to standard error                                                                          |
| `--no-color`          | `NO_COLOR`          | color is on                     | Turn off color                                                                                                    |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Address of the OwnSand API                                                                                        |

A flag takes priority over its variable. The diagnostic lines from `--verbose` contain no credentials, commands, output or file contents.

## Output in scripts {#scripts}

- With `--format json`, the CLI writes one JSON object. Field names have the form `sandbox_id`, states have the form `SANDBOX_STATE_RUNNING`, and large integers such as `memory_mib` are strings.
- Lists have at most 50 entries, or up to 200 with `--page-size`. If there are more, the JSON has the field `next_page_token`. In the text format, the CLI prints `More results: pass --page-token <token>`. Pass this value to `--page-token`.
- Results go to standard output. Messages and errors go to standard error.

This example deletes all running sandboxes with the label `owner=ci` on the first page of the list:

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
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
