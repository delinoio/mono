# Runner images

A runner starts from an OwnSand image. The image must contain the tools that the work needs, because each runner starts as a new sandbox, which SandRun deletes after the work.

A runner profile can use one of two sources:

- **OwnSand base image of the guest OS:** the image that you installed on the devices.
- **OwnSand template:** the saved disk of a sandbox in which you installed your tools.

The Linux base image that you build for OwnSand contains only BusyBox. It is enough to try out dev sessions, but not for GitHub Actions jobs or typical builds. First [supply a larger Linux image](/guide/ownsand/larger-linux-image), for example one from Debian or Ubuntu. Then add your tools with a template.

## Requirements for each type of work

All runners need internet access. SandRun creates every sandbox with outbound network access.

| Work                | The image must contain                                                                                                                                             | SandRun installs if missing                    |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------- |
| GitHub Actions jobs | `/bin/sh`, `curl` or `wget`, `tar` with gzip, `sha256sum` or `shasum`. On Linux: a distribution that the GitHub Actions runner supports, with its package manager. | GitHub Actions runner in `/opt/actions-runner` |
| Dev sessions        | `/bin/sh`, `tar`, `xargs`, and the tools of your project                                                                                                           | Nothing                                        |

- If the image already has the GitHub Actions runner in `/opt/actions-runner`, SandRun uses it.
- SandRun installs missing programs each time a runner starts. If your image already contains them, runners start faster and do not depend on the download.
- For GitHub Actions, GitHub supports Debian 10, Ubuntu 20.04, Fedora 29, Red Hat Enterprise Linux 8 and later versions of these, among other Linux distributions. Alpine Linux is not on the list.

## Properties of a runner

- Commands, jobs and sessions run as `root` in Linux and macOS guests. Some tools, such as Homebrew, refuse to run as `root`. Run them as another user in your scripts.
- A Linux guest has no service manager such as `systemd`. Services that you install do not start on their own, so start them in the job or session.
- SandRun does not install or start Docker. In GitHub Actions, container jobs, service containers and Docker actions need Docker, so do not use them unless you have tested them with your image.
- The image architecture must match the device. An `amd64` template does not run on an `arm64` device.

## Create a template

You need the [Delino CLI](/guide/ownsand/cli) or the OwnSand console, and an OwnSand API key. The commands use a Debian or Ubuntu base image.

1. Create a sandbox. Use the smallest disk that is large enough, because a runner profile cannot use a smaller disk than its template.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Install the tools. This example adds the tools for C or C++ builds.

   ```sh
   delino ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Save a snapshot, and copy its ID. Repeat the second command until the state is `SNAPSHOT_STATE_READY`.

   ```sh
   delino ownsand snapshot create <sandbox-id>
   delino ownsand snapshot get <snapshot-id>
   ```

4. If you have more than one device for this work, export the snapshot. Without an export, only the device that has the snapshot can start runners from it.

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

   OwnSand charges for storing exported snapshots. An exported snapshot works on devices with the same operating system and architecture.

5. Create the template, and copy its ID from the output:

   ```sh
   delino ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

6. Delete the sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

7. In the SandRun console, create or edit a runner profile. Select **OwnSand template** in **Source**, and enter the **Template ID**.

SandRun checks the template when you save the profile. It rejects a template that does not exist or that has a different guest system.

**Warning:** Everything in the template is available to every job or session that uses it. Do not save long-lived credentials in it. If a tool needs a credential, use one with the least access possible.

## macOS templates

- First build the macOS base image on the Mac. The [OwnSand guide](/guide/ownsand) explains how.
- One Mac runs at most two macOS sandboxes at the same time. This is an Apple limit, and it includes sandboxes that SandRun did not create.
- OwnSand runs at most one sandbox of the same macOS origin at a time. All sandboxes and templates that you made from the same macOS sandbox have the same origin. A profile with a macOS template therefore runs one runner at a time, even if you have more than one Mac.
- Delete the source sandbox after you create the template. While it exists, no runner can start from the template.

To run two macOS runners at the same time, use the base image as the source, or make a second template from a different sandbox and use it in a second profile.

## Update an image

1. Create a sandbox from the current template with `delino ownsand sandbox create --template <template-id> --idle-ttl 2h --vcpu 2 --memory 4096 --disk 20`. The flag `--memory` is in MiB and `--disk` is in GiB.
2. Update the tools, save a new snapshot and create a new template.
3. Change the **Template ID** in the runner profile.

Runners that have already started keep the old image, and new runners use the new one. After the last runner that uses the old image has ended, delete the old template and its snapshot in OwnSand.

## Test an image

SandRun deletes a runner that fails to start, so you cannot inspect it. Test the image in OwnSand instead. Create a sandbox from the template with the same resources as the profile, and run the commands that your work needs:

```sh
delino ownsand sandbox exec <sandbox-id> -- sh -c '
  if command -v sha256sum >/dev/null; then
    checksum=sha256sum
  elif command -v shasum >/dev/null; then
    checksum=shasum
  else
    printf "Install either sha256sum or shasum.\n" >&2
    exit 1
  fi
  command -v curl bash git tar "$checksum" && uname -m && curl -fsSI https://github.com | head -n 1
'
```

The command prints tool paths, the architecture and the HTTP status of GitHub. It requires either `sha256sum` or `shasum`. If neither is available, install one in the image.
