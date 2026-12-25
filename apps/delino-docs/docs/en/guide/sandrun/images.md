# Runner images

A runner starts from an OwnSand image. The image must contain the tools that the work needs, because each runner starts as a new sandbox and SandRun deletes it after the work.

A runner profile has two possible sources:

- **OwnSand base image of the guest OS:** the image that you installed on the devices.
- **OwnSand template:** the saved disk of a sandbox in which you installed your tools.

The Linux base image that you build for OwnSand contains only BusyBox. It is sufficient for a test of dev sessions, but not for GitHub Actions jobs, agent sessions or usual builds. First [supply a larger Linux image](/guide/ownsand/larger-linux-image), for example one from Debian or Ubuntu. Then add your tools with a template.

## Requirements for each type of work

All runners need access to the internet. SandRun creates every sandbox with outbound network access.

| Work                | The image must contain                                                                                                                                             | SandRun installs when it is missing            |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------- |
| GitHub Actions jobs | `/bin/sh`, `curl` or `wget`, `tar` with gzip, `sha256sum` or `shasum`. On Linux: a distribution that the GitHub Actions runner supports, with its package manager. | GitHub Actions runner in `/opt/actions-runner` |
| Claude Code         | `/bin/sh`, `git` 2.24 or later, `curl`, `bash`                                                                                                                     | Claude Code 2.1.224 or later                   |
| Cursor              | `/bin/sh`, `curl`, `bash`                                                                                                                                          | Cursor CLI (`agent`)                           |
| Devin               | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                   | Devin CLI (`devin`)                            |
| Dev sessions        | `/bin/sh`, `tar`, `xargs`, and the tools of your project                                                                                                           | Nothing                                        |

- If the image already has the GitHub Actions runner in `/opt/actions-runner`, SandRun uses it. The same applies to `claude`, `agent` and `devin` on the `PATH` or in `~/.local/bin`. SandRun installs `claude` again only when it is older than 2.1.224.
- SandRun installs these programs each time a runner starts. If your image contains them, runners start faster and do not depend on the download.
- `curl` and `bash` are necessary for an agent only when SandRun must install its program. The installers of the vendors also use common commands such as `tar`, `mktemp` and `sha256sum`.
- Cursor does not need `git` to start, but its agent needs `git` to clone a repository.
- For GitHub Actions, GitHub supports these Linux distributions, among others: Debian 10, Ubuntu 20.04, Fedora 29 and Red Hat Enterprise Linux 8, or later versions. Alpine Linux is not in the list.

## Properties of a runner

- Commands, jobs and sessions run as `root` in Linux and macOS guests. Some tools refuse to run as `root`, for example Homebrew. Use another user for them in your scripts.
- A Linux guest has no service manager such as `systemd`. A service that you install does not start by itself. Start it in the job or session.
- SandRun does not install or start Docker. Container jobs, service containers and Docker actions of GitHub Actions need Docker, so do not use them unless you tested them with your image.
- The architecture of the image must match the device. An `amd64` template does not run on an `arm64` device.

## Create a template

You need the [OwnSand CLI](/guide/ownsand) or the OwnSand console, and an OwnSand API key. The commands use a Debian or Ubuntu base image.

1. Create a sandbox. Use the smallest disk that is sufficient, because a runner profile cannot use a disk that is smaller than the disk of the template.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Install the tools. This example adds the tools for agents and C or C++ builds.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Optional: Install an agent program, so that runners start faster. This example installs Claude Code.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
   ```

4. Save a snapshot, and copy its ID. Repeat the second command until the state is `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. If you have more than one device for this work, export the snapshot. Without an export, only the device that has the snapshot can start runners from it.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand charges for the storage of exported snapshots. An exported snapshot works on devices with the same operating system and architecture.

6. Create the template, and copy its ID from the output:

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Delete the sandbox:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. In the SandRun console, create or edit a runner profile. Select **OwnSand template** in **Source**, and enter the **Template ID**.

When the link is active, SandRun checks the template when you save the profile. It rejects a template that does not exist or that has a different guest system.

**Warning:** Everything in the template is available to each job or session that uses it. Do not save long-lived credentials in it. If a tool needs a credential, use one with the smallest possible access.

## macOS templates

- Build the macOS base image on the Mac first. The [OwnSand guide](/guide/ownsand) explains how.
- One Mac runs at most two macOS sandboxes at the same time. This is an Apple limit, and it includes sandboxes that SandRun did not create.
- OwnSand runs at most one sandbox of the same macOS origin at a time. All sandboxes and templates that you made from the same macOS sandbox have the same origin. Thus a profile with a macOS template runs one runner at a time, also when you have more than one Mac.
- Delete the source sandbox after you create the template. While it exists, no runner can start from the template.

To run two macOS runners at the same time, use the base image as the source, or make a second template from a different sandbox and use it in a second profile.

## Update an image

1. Create a sandbox from the current template with `ownsand sandbox create --template <template-id>`.
2. Update the tools, save a new snapshot and create a new template.
3. Change the **Template ID** in the runner profile.

Runners that already started keep the old image. New runners use the new one. After the last runner ended, delete the old template and its snapshot in OwnSand.

## Test an image

SandRun deletes a runner when its start fails, so you cannot examine it. Test the image in OwnSand instead. Create a sandbox from the template with the same resources as the profile, and run the commands that your work needs:

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

The command prints the path of each tool, the architecture and the HTTP status of GitHub. A missing path shows a tool that you must install.
