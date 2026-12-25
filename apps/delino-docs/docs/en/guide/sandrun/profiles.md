# Runner profiles

A runner profile describes one kind of runner. SandRun uses it to create sandboxes for jobs and sessions. You need one profile for each combination of work, image and size.

Owners and admins create, change and delete profiles. All members can see them.

## Create a profile

1. Open **Runner profiles** in the SandRun console and select **Create runner profile**.
2. Enter the fields that the table explains.
3. Select **Create profile**.

| Field                            | Default                      | Rules and effect                                                                                                                                                            |
| -------------------------------- | ---------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Name**                         | —                            | 1 to 40 lowercase letters, digits and single hyphens. It is unique in the organization. A GitHub job profile gets the label `sandrun-<name>`.                               |
| **Workload kind**                | **GitHub job**               | **GitHub job**, **Agent session** or **Dev session**. You cannot change it later.                                                                                           |
| **Agent integration**            | —                            | Only for agent sessions: the vendor account that this profile serves. You cannot change it later.                                                                           |
| **Guest OS**                     | **Linux**                    | **Linux** or **macOS**. You cannot save a profile for Windows.                                                                                                              |
| **Workspace path**               | —                            | Only for dev sessions: the absolute directory in the guest that receives your files, for example `/root/work`. Commands start in it. SandRun creates it when it is missing. |
| **Source**                       | OwnSand base image           | **OwnSand base image of the guest OS** or **OwnSand template**. See [Runner images](/guide/sandrun/images).                                                                 |
| **Template ID**                  | —                            | The ID of an OwnSand template with the same guest system.                                                                                                                   |
| **vCPUs**                        | `2`                          | 1 to 1024                                                                                                                                                                   |
| **Memory (MiB)**                 | `4096`                       | 1 to 16777216                                                                                                                                                               |
| **Disk (GiB)**                   | `32`                         | 1 to 1048576, and at least the disk size of the image or template                                                                                                           |
| **Idle TTL (minutes)**           | `30`                         | Greater than zero, and not longer than the maximum TTL                                                                                                                      |
| **Maximum TTL (hours)**          | `6`                          | Greater than zero, at most 168 hours (7 days)                                                                                                                               |
| **Maximum queue wait (minutes)** | `60`                         | Greater than zero, at most 1440 minutes (24 hours)                                                                                                                          |
| **Priority**                     | Default of the workload kind | **High**, **Normal** or **Low**. The default is **High** for GitHub jobs, and **Normal** for agent sessions and dev sessions.                                               |
| **Warm count**                   | `0`                          | 0 to 10 runners that wait for work                                                                                                                                          |

The network mode is always **Outbound only**. A runner can connect to the internet, but not to the device or its local network.

The resources must also fit in the limits of at least one device. If no device can ever run the profile, its requests end with **No eligible device**.

## Time limits

- **Maximum TTL** is the longest life of a sandbox. It counts from the creation of the sandbox, and includes the preparation and the time that a warm runner waits. When it ends, OwnSand deletes the sandbox and the work in it stops. Set it to more than the longest job or session.
- **Idle TTL** deletes a sandbox in which nothing runs. A running job, agent or command keeps the sandbox active. For a dev session, each command and file transfer starts the time again.
- **Maximum queue wait** is the longest time that a request waits for a runner. Then the request ends with **Expired**. For Claude Code, the wait is at most 15 minutes, also when the profile has a higher value.

## Priority

SandRun starts waiting requests with a higher priority first. Requests with the same priority start in the order of their arrival. A request keeps the priority that the profile had when the request arrived. SandRun never stops running work for a request with a higher priority. See [Queue and runners](/guide/sandrun/queue).

## Warm runners

A warm runner is a sandbox that is ready before work arrives. It removes the time to create a sandbox and to install programs from the wait of the first request.

- SandRun starts warm runners only when no request waits for capacity.
- When another request needs the capacity, SandRun deletes a warm runner of the profile with the lowest priority.
- A warm runner holds its vCPUs, memory and disk on the device while it waits.
- For a GitHub job profile, SandRun keeps the warm count for each connected GitHub organization. With two organizations and a warm count of 2, there are up to 4 warm runners.
- When a warm runner reaches a time limit, OwnSand deletes it and SandRun creates a new one. A job that a warm runner takes shortly before its maximum TTL does not get more time. Use a long maximum TTL for profiles with warm runners.
- If an agent integration has more than one profile, only the oldest profile gets requests. Do not set a warm count for the other profiles.

If a warm runner cannot start, SandRun waits and tries again. When OwnSand rejects the sandbox three times in a row, for example because the template does not exist, SandRun stops. Save the profile again after you correct it.

## Examples

| Use                                | Workload kind | Source                 | Resources                  | Idle TTL | Maximum TTL | Queue wait | Priority | Warm count |
| ---------------------------------- | ------------- | ---------------------- | -------------------------- | -------- | ----------- | ---------- | -------- | ---------- |
| Pull request checks                | GitHub job    | Template `linux-ci`    | 4 vCPUs, 8192 MiB, 40 GiB  | 30 min   | 12 h        | 60 min     | High     | 1          |
| Nightly builds that can wait       | GitHub job    | Template `linux-ci`    | 8 vCPUs, 16384 MiB, 80 GiB | 30 min   | 12 h        | 1440 min   | Low      | 0          |
| Claude Code sessions               | Agent session | Template `linux-agent` | 4 vCPUs, 8192 MiB, 40 GiB  | 60 min   | 24 h        | 15 min     | Normal   | 1          |
| macOS builds from a Linux computer | Dev session   | Template `macos-dev`   | 4 vCPUs, 8192 MiB, 80 GiB  | 60 min   | 8 h         | 30 min     | Normal   | 0          |

## Change a profile

Select **Edit** on the **Runner profiles** page. Changes apply to runners that start after the change. Running work keeps its settings, and waiting requests keep their priority.

If you change the name of a GitHub job profile, its label changes too. Change `runs-on` in your workflows at the same time. SandRun removes the waiting runners that have the old label. While an old runner still finishes a job, you cannot use the old name for another profile.

## Delete a profile

Select **Delete** and confirm. SandRun ends the waiting requests of the profile with **Canceled** and **Profile deleted**, and deletes its warm and waiting runners. Busy runners finish their work.
