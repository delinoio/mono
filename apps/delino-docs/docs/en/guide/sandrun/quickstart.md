# Quickstart

This guide sets up SandRun and runs a command in a dev session. A dev session needs no GitHub organization and no agent vendor, so it is the fastest way to check the full path.

## Before you start

You need:

- An OwnSand organization with an online Linux device. The device must have the Linux base image, and its limits must allow 2 vCPUs, 2048 MiB of memory and 10 GiB of disk. The [OwnSand quickstart](/guide/ownsand/quickstart) explains how to add a device and link a billing account.
- The owner or admin role in the OwnSand organization, to create an API key.
- `git` on your computer.

## 1. Create an organization

1. Open the [SandRun console](https://sandrun.delino.io) and select **Sign in with Delino**.
2. Select **Create organization**, enter a name and select **Create**.

You are the owner of the new organization. The **Overview** page shows the card **Set up SandRun** with the next steps.

## 2. Link OwnSand

1. In the [OwnSand console](https://ownsand.delino.io), open **API keys**, select **Create API key** and copy the key. It starts with `osk_`.
2. In the SandRun console, open **Integrations** and select **Link OwnSand**.
3. Enter the **OwnSand organization ID** and the **OwnSand API key**, and select **Link**. The organization ID is the UUID in the address of the OwnSand console after `/orgs/`.

The link shows **Active**, and the **Overview** page lists your devices in **Device pool**.

## 3. Create a runner profile

1. Open **Runner profiles** and select **Create runner profile**.
2. Enter these values, and keep the other default values:

   | Field              | Value                                  |
   | ------------------ | -------------------------------------- |
   | **Name**           | `linux-dev`                            |
   | **Workload kind**  | **Dev session**                        |
   | **Guest OS**       | **Linux**                              |
   | **Workspace path** | `/root/work`                           |
   | **Source**         | **OwnSand base image of the guest OS** |
   | **vCPUs**          | `2`                                    |
   | **Memory (MiB)**   | `2048`                                 |
   | **Disk (GiB)**     | `10`                                   |

3. Select **Create profile**.

The Linux base image of OwnSand contains only the basic commands of BusyBox. That is sufficient for this guide. For real work, [build a larger image](/guide/sandrun/images).

## 4. Create a personal API key

1. Open **API keys** and select **Create API key**.
2. Enter a name, select a time in **Expires after**, and select **Create key**.
3. Copy the key. The console shows it only once. It starts with `sandrun_`.

## 5. Install the CLI

Download the file for your computer from the [SandRun CLI releases](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true). The file name has the form `sandrun-<system>-<architecture>`. The release also contains `SHA256SUMS` to check the download.

On Linux and macOS, install the file:

```sh
sudo install -m 0755 sandrun-<system>-<architecture> /usr/local/bin/sandrun
sandrun version
```

On Windows, rename `sandrun-windows-<architecture>.exe` to `sandrun.exe`, and move it to a directory in your `PATH`.

`sandrun version` prints the version number.

## 6. Give the key to the CLI

The organization ID is the UUID in the address of the SandRun console after `/orgs/`.

In Bash:

```bash
read -rs -p 'API key: ' SANDRUN_API_KEY
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

In zsh, the default shell of macOS, only the first line is different:

```sh
read -rs 'SANDRUN_API_KEY?API key: '
export SANDRUN_API_KEY
sandrun org use <organization-id>
```

In PowerShell 7.1 or later:

```powershell
$env:SANDRUN_API_KEY = Read-Host -Prompt 'API key' -MaskInput
sandrun org use <organization-id>
```

`sandrun org use` saves the organization ID as the default. The variable with the key is available only in the current terminal.

## 7. Run a command

1. List the profiles for dev sessions. The output contains `linux-dev`.

   ```sh
   sandrun session profiles
   ```

2. Create a dev session, and wait until it runs:

   ```sh
   sandrun session create --wait 10m linux-dev
   ```

   The command prints the session. The state is `REQUEST_STATE_RUNNING`. Copy the value of `dev_session_id`.

3. Open a directory of a Git repository, and copy its files into the session:

   ```sh
   sandrun session sync <session-id>
   ```

   The last line of the output shows the number of files, for example `Uploaded 12, deleted 0 and skipped 0 files; sent 40960 bytes.`

4. Run a command. It starts in the workspace, so it lists your files.

   ```sh
   sandrun session exec <session-id> -- ls -l
   ```

5. Delete the session:

   ```sh
   sandrun session delete <session-id>
   ```

If a step does not give this result, see [Troubleshooting](/guide/sandrun/troubleshooting).

## Next steps

- [Runner images](/guide/sandrun/images) explains how to add your tools to the image.
- [GitHub Actions](/guide/sandrun/github-actions) connects a GitHub organization.
- [Agent sessions](/guide/sandrun/agent-sessions) connects Claude Code, Cursor or Devin.
- [MCP server](/guide/sandrun/mcp) lets a coding agent use dev sessions.
