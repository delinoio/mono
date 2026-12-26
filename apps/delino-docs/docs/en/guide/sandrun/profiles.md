# Runner profiles

A runner profile describes one kind of runner. SandRun uses it to create sandboxes for jobs and sessions. You need one profile for each combination of work, image and size.

Owners and admins create, change and delete profiles. All members can see them.

## Create a profile

1. Open **Runner profiles** in the SandRun console and select **Create runner profile**.
2. Fill in the fields described in the table.
3. Select **Create profile**.

| Field                            | Default                      | Rules and effect                                                                                                                                                              |
| -------------------------------- | ---------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Name**                         | —                            | 1 to 40 lowercase letters, digits and single hyphens. It is unique in the organization. A GitHub job profile gets the label `sandrun-<name>`.                                 |
| **Workload kind**                | **GitHub job**               | **GitHub job**, **Agent session** or **Dev session**. You cannot change it later.                                                                                             |
| **Agent integration**            | —                            | Only for agent sessions: the vendor account that this profile serves. You cannot change it later.                                                                             |
| **Guest OS**                     | **Linux**                    | **Linux** or **macOS**. You cannot save a profile for Windows.                                                                                                                |
| **Workspace path**               | —                            | Only for dev sessions: the absolute directory in the guest that receives your files, for example `/root/work`. Commands start in it. SandRun creates it if it does not exist. |
| **Source**                       | OwnSand base image           | **OwnSand base image of the guest OS** or **OwnSand template**. See [Runner images](/guide/sandrun/images).                                                                   |
| **Template ID**                  | —                            | The ID of an OwnSand template with the same guest system.                                                                                                                     |
| **vCPUs**                        | `2`                          | 1 to 1024                                                                                                                                                                     |
| **Memory (MiB)**                 | `4096`                       | 1 to 16777216                                                                                                                                                                 |
| **Disk (GiB)**                   | `32`                         | 1 to 1048576, and at least the disk size of the image or template                                                                                                             |
| **Idle TTL (minutes)**           | `30`                         | Greater than zero, and not longer than the maximum TTL. Without a maximum TTL, at most 10080 minutes (7 days)                                                                 |
| **Maximum TTL (hours)**          | `6`                          | Greater than zero, at most 168 hours (7 days). For dev sessions without a maximum lifetime, leave the field empty                                                             |
| **Maximum queue wait (minutes)** | `60`                         | Greater than zero, at most 1440 minutes (24 hours)                                                                                                                            |
| **Priority**                     | Default of the workload kind | **High**, **Normal** or **Low**. The default is **High** for GitHub jobs, and **Normal** for agent sessions and dev sessions.                                                 |
| **Warm count**                   | `0`                          | 0 to 10 runners that wait for work                                                                                                                                            |

The network mode is always **Outbound only**. Runners can connect to the internet, but not to the device or its local network.

The resources must also fit within the limits of at least one device. If no device can ever run the profile, its requests end with **No eligible device**.

## Time limits

- **Maximum TTL** is the longest time that a sandbox can exist. It starts when the sandbox is created, so it includes preparation and the time that a warm runner waits. When it runs out, OwnSand deletes the sandbox and the work in it stops. Set it longer than your longest job or session. Only a dev session profile can have no maximum TTL. Its sessions continue until someone deletes them, their idle TTL ends or they fail.
- **Idle TTL** deletes a sandbox in which nothing runs. A running job, agent or command keeps the sandbox active. For a dev session, each command and file transfer restarts the timer. The timer does not run while a dev session is paused.
- **Maximum queue wait** is the longest time that a request waits for a runner. After that, the request ends with **Expired**. For Claude Code, the wait is at most 15 minutes, even if the profile has a higher value.

## Priority

SandRun starts waiting requests with a higher priority first. Requests with the same priority start in the order in which they arrived. A request keeps the priority that the profile had when the request arrived. SandRun never stops running work to make room for a request with a higher priority. See [Queue and runners](/guide/sandrun/queue).

## Warm runners

A warm runner is a sandbox that is ready before work arrives. The first request does not have to wait for a sandbox to be created and programs to be installed.

- SandRun starts warm runners only when no request waits for capacity.
- When another request needs the capacity, SandRun deletes a warm runner of the profile with the lowest priority.
- A warm runner holds its vCPUs, memory and disk on the device while it waits.
- For a GitHub job profile, SandRun keeps the warm count for each connected GitHub organization. With two organizations and a warm count of 2, you get up to 4 warm runners.
- When a warm runner reaches a time limit, OwnSand deletes it and SandRun creates a new one. If a warm runner takes a job shortly before its maximum TTL, the job does not get more time. Use a long maximum TTL for profiles with warm runners.
- If an agent integration has more than one profile, only the oldest profile gets requests. Do not set a warm count for the other profiles.

If a warm runner cannot start, SandRun waits and tries again. When OwnSand rejects the sandbox three times in a row, for example because the template does not exist, SandRun stops trying. Correct the profile and save it again.

## Examples

| Use                                | Workload kind | Source                 | Resources                  | Idle TTL | Maximum TTL | Queue wait | Priority | Warm count |
| ---------------------------------- | ------------- | ---------------------- | -------------------------- | -------- | ----------- | ---------- | -------- | ---------- |
| Pull request checks                | GitHub job    | Template `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 min   | 12 h        | 60 min     | High     | 1          |
| Nightly builds that can wait       | GitHub job    | Template `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 min   | 12 h        | 1440 min   | Low      | 0          |
| Claude Code sessions               | Agent session | Template `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 min   | 24 h        | 15 min     | Normal   | 1          |
| macOS builds from a Linux computer | Dev session   | Template `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 min   | 8 h         | 30 min     | Normal   | 0          |

## Change a profile

Select **Edit** on the **Runner profiles** page. Changes apply only to runners that start afterward. Running work keeps its settings, and waiting requests keep their priority.

If you change the name of a GitHub job profile, its label changes too. Change `runs-on` in your workflows at the same time. SandRun removes waiting runners that have the old label. While an old runner is still finishing a job, you cannot use the old name for another profile.

## Delete a profile

Select **Delete** and confirm. SandRun ends the waiting requests of the profile with **Canceled** and **Profile deleted**, and deletes its warm and waiting runners. Busy runners finish their work.
