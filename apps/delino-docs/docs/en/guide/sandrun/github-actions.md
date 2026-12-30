# GitHub Actions

SandRun runs GitHub Actions jobs on your devices. When GitHub queues a job with a SandRun label, SandRun starts a new sandbox, registers it as a self-hosted runner for one job, and deletes it after the job.

## Before you start

You need:

- A GitHub organization on github.com, and a GitHub account with admin access to it, such as an organization owner. SandRun connects the organization only for such an account. Personal accounts and GitHub Enterprise Server are not supported.
- Admin access to SandRun in your Delino organization, and OwnSand devices in that organization. See [Use OwnSand devices](/guide/sandrun/ownsand-link).
- An image that meets the [requirements for GitHub Actions jobs](/guide/sandrun/images). The BusyBox base image does not.
- A billing account that has an active subscription and credit, with your Delino organization linked to it. Each job that starts on a SandRun runner costs 5 credits. See [Set up billing](/guide/accounts-billing#set-up-billing).

## Connect a GitHub organization

1. In the [SandRun console](https://console.delino.io/products/sandrun), open **Integrations** and select **Connect GitHub**.
2. In GitHub, select the organization. Select all repositories, or only those whose jobs you want SandRun to run. Install the app and approve the request.
3. GitHub returns to the SandRun console, and the console links the installation. If the console asks for an organization, select the SandRun organization you started from and select **Link installation**.

The **GitHub** section of **Integrations** shows the organization with the state **Active** and its runner group.

The link that **Connect GitHub** opens works once and expires after 10 minutes. If it has expired, start again from **Integrations**. One GitHub organization can link to only one SandRun organization. A SandRun organization can connect more than one GitHub organization.

The app has these permissions:

| Permission                               | Use                                                                                         |
| ---------------------------------------- | ------------------------------------------------------------------------------------------- |
| Organization, self-hosted runners: write | Create and remove runners, list runner groups, and check your admin access when you connect |
| Repository, actions: read                | Receive an event when a job is queued, starts or ends                                       |
| Repository, metadata: read               | GitHub requires it for every app                                                            |

The app cannot read your code. A job gets access to the repository through its own `GITHUB_TOKEN`, as on any runner.

## Select the repositories

A job runs in SandRun only when both of these conditions are true:

- The GitHub App is installed on the repository. Otherwise SandRun does not see the job. You can change the repositories in the app's settings in GitHub.
- The runner group allows the repository. SandRun registers its runners in the group **Default**, unless you select another one.

To use another runner group, create it in GitHub first. GitHub allows additional groups only on its Team and Enterprise plans. Then open **Integrations**, select **Change runner group** and select the group. Runners that start after the change use the new group.

## Create a runner profile

1. Open **Runner profiles** and select **Create runner profile**.
2. Set **Workload kind** to **GitHub job**, and enter the other fields. [Runner profiles](/guide/sandrun/profiles) explains them.
3. Save the profile. The list shows the label for `runs-on`, with a button to copy it.

The label is `sandrun-` followed by the profile name. Set the **Maximum TTL** longer than your longest job, because a sandbox that reaches it stops in the middle of the job.

## Use the label in a workflow

For a profile named `linux-build`:

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Rules for `runs-on`:

- Use exactly one SandRun label. You can add `self-hosted`, for example `runs-on: [self-hosted, sandrun-linux-build]`.
- Do not add other labels, such as `linux` or `x64`. SandRun ignores a job that has them, and the job stays queued in GitHub.
- The label must be the name of an existing profile. SandRun ignores all other names.

To run a job on two systems, put both labels in a matrix:

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## What you see when a job runs

1. GitHub shows the job as queued. The **Overview** and **Requests** pages in SandRun show a request with the state **Queued**, the repository and the job name.
2. SandRun creates a sandbox and starts the runner program. The **Runners** page shows **Creating**, **Preparing** and **Waiting for work**. The first start of an image without the runner program takes longer, because SandRun installs it.
3. GitHub gives the job to a runner. The request changes to **Running** and the runner to **Busy**. The runner has the name `sandrun-` and its runner ID in GitHub.
4. The job ends. The request changes to **Ended** with **Completed**, whether the job succeeded or failed. The logs and the result of the job are in GitHub.

GitHub, not SandRun, selects the runner for a job. When two jobs with the same label wait, the runner that SandRun started for one job can take the other one. SandRun starts one runner for each waiting job, so each job gets a runner.

## Cancellation, time limits and re-runs

| Event                                                    | Result                                                                                                                                                                 |
| -------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| You cancel the workflow while the job waits              | The request ends with **Canceled**. SandRun removes the runner that is no longer needed.                                                                               |
| You cancel the workflow while the job runs               | GitHub stops the job on the runner. SandRun deletes the sandbox.                                                                                                       |
| The job reaches `timeout-minutes`                        | GitHub cancels the job. GitHub's default is 360 minutes.                                                                                                               |
| The request waits longer than **Maximum queue wait**     | The request ends with **Expired**. SandRun starts no runner for it, but the job stays queued in GitHub until a runner takes it or until GitHub ends it after 24 hours. |
| An admin selects **Cancel** for a waiting request        | The same as above: the job stays queued in GitHub. Cancel the workflow in GitHub too.                                                                                  |
| The sandbox reaches **Maximum TTL**, or a device is lost | The runner disappears. GitHub marks the job as failed after it loses the connection.                                                                                   |
| You re-run the job                                       | GitHub creates a new job, so SandRun creates a new request and a new sandbox.                                                                                          |

## Data between jobs

Each job starts with a new sandbox. Files, containers and tool caches from the previous job are not available. To keep data between jobs, use these methods:

- `actions/cache` and `actions/upload-artifact` save the data in GitHub.
- A [template](/guide/sandrun/images) contains the tools and dependencies that all jobs need.

## Features that need more setup

- **Container jobs, service containers and Docker actions:** GitHub supports them only on Linux with Docker. SandRun does not install or start Docker. Do not use them unless you have tested them with your image.
- **Setup actions**, such as `actions/setup-node`, download the tool in every job. To save this time, install the tool in the image.
- **Homebrew on macOS:** Jobs run as `root`, and Homebrew refuses to run as `root`. Install the packages in the image.
- **Windows jobs:** Not available.

## Public repositories and forks

**Warning:** A pull request from a fork can run its own code on a self-hosted runner. Each job has a new virtual machine and cannot connect to your local network, but it can use the resources of your device and the internet. GitHub recommends self-hosted runners only for private repositories.

- Each runner group in GitHub has a setting that allows public repositories. Keep it off unless you accept the risk.
- In the GitHub organization's Actions settings, require approval for workflows from outside contributors.
- Do not put secrets in the image. All code in the job can read them.

## Suspend, uninstall or disconnect

- When you suspend the app in GitHub, the installation changes to **Suspended**. SandRun cancels its waiting requests and ignores new jobs until you activate the app again.
- When you uninstall the app in GitHub, the installation changes to **Deleted**. Select **Unlink** to remove it from the list.
- When you select **Unlink** in **Integrations**, SandRun cancels the waiting requests and deletes the waiting runners. Jobs on busy runners can still finish in GitHub, but SandRun no longer shows them. The app stays installed in GitHub.

To connect the same GitHub organization again, uninstall the app in GitHub, and then select **Connect GitHub**.

If you rename the GitHub organization and new runners do not start, unlink the installation and connect it again.

## Next steps

- [Runner images](/guide/sandrun/images)
- [Queue and runners](/guide/sandrun/queue)
- [Troubleshooting](/guide/sandrun/troubleshooting)
