# SandRun

SandRun runs GitHub Actions jobs, coding-agent sessions and dev sessions on the devices of an OwnSand organization. Each job or session gets a new sandbox, and SandRun deletes the sandbox when the work ends.

SandRun is for teams that already own a few machines and want to use all of them for all work. CI jobs, agents and builds wait in one queue, so no device stays idle for one type of work while another type waits.

## Types of work

| Work                | How it starts                                                                     |
| ------------------- | --------------------------------------------------------------------------------- |
| GitHub Actions jobs | A workflow job uses the label of a runner profile.                                |
| Agent sessions      | Cursor or Devin requests a runner for a session.                                  |
| Dev sessions        | A member or a coding agent creates a sandbox to build and test on another system. |

## Concepts

- An **organization** holds the members, the settings and the queue. It links to one OwnSand organization, which owns the devices.
- An **integration** brings work to SandRun. It is a GitHub installation or an account of a coding-agent vendor. Dev sessions need no integration.
- A **runner profile** describes one kind of runner: the type of work, the guest operating system, the image, the resources, the time limits and the priority.
- A **request** is one unit of work: one job, one agent session or one dev session. It waits in the queue until a device has capacity.
- A **runner** is one OwnSand sandbox that SandRun creates from a runner profile. It serves at most one request and is never used again.

This is the path of all work:

1. An event creates a request for a runner profile, and the request enters the queue.
2. SandRun asks OwnSand for a sandbox. OwnSand selects a device that has enough free resources.
3. SandRun prepares the sandbox and starts the work.
4. The work ends, and SandRun deletes the sandbox with all its files.

## Supported platforms

| Item                     | Supported                                                                       |
| ------------------------ | ------------------------------------------------------------------------------- |
| Guest systems of runners | Linux and macOS                                                                 |
| Devices                  | All [OwnSand devices](/guide/ownsand). macOS runners need an Apple silicon Mac. |
| SandRun CLI              | Linux, macOS and Windows, on `amd64` and `arm64`                                |
| Architecture of a runner | The same as the architecture of its device                                      |

## Current limits

- Runners cannot use Windows. The console shows Windows as a guest system, but you cannot save such a profile.
- GitHub Actions jobs need a GitHub organization on github.com. SandRun does not support repositories of personal accounts or GitHub Enterprise Server.
- Agent sessions need a vendor plan that includes self-hosted runners. OpenAI Codex sessions are not available. The console lists OpenAI Codex as a vendor, but you cannot save a runner profile for it.
- The CLI works with a personal API key, and such a key works only for dev sessions. Use the console for all other tasks. See [CLI reference](/guide/sandrun/cli).
- Dev sessions have no interactive terminal and no standard input. You cannot pause them or forward a port.
- SandRun does not stop running work to make room for work with a higher priority.
- SandRun sends no notifications and has no public webhook.

## Costs

SandRun does not charge you in this version. OwnSand charges its usual [usage prices](/guide/accounts-billing/prices) for the sandboxes that SandRun creates. SandRun reaches the sandboxes through the Delino relay, so command output and file transfers of dev sessions count as relay data.

## Find a page

| Task                                                | Page                                              |
| --------------------------------------------------- | ------------------------------------------------- |
| Set up SandRun and run a first command              | [Quickstart](/guide/sandrun/quickstart)           |
| Connect or change the OwnSand organization          | [OwnSand link](/guide/sandrun/ownsand-link)       |
| Build an image with the tools that your work needs  | [Runner images](/guide/sandrun/images)            |
| Set resources, time limits and priorities           | [Runner profiles](/guide/sandrun/profiles)        |
| Run CI jobs                                         | [GitHub Actions](/guide/sandrun/github-actions)   |
| Run Cursor or Devin                                 | [Agent sessions](/guide/sandrun/agent-sessions)   |
| Build and test on another system from your computer | [Dev sessions](/guide/sandrun/dev-sessions)       |
| Let a coding agent use dev sessions                 | [MCP server](/guide/sandrun/mcp)                  |
| Understand why work waits or ended                  | [Queue and runners](/guide/sandrun/queue)         |
| Manage people, keys and settings                    | [Organization](/guide/sandrun/organization)       |
| Look up commands and flags                          | [CLI reference](/guide/sandrun/cli)               |
| Use dev sessions from a Go program                  | [Go SDK](/guide/sandrun/go-sdk)                   |
| Review what SandRun stores and who can read it      | [Security and data](/guide/sandrun/security)      |
| Fix a problem                                       | [Troubleshooting](/guide/sandrun/troubleshooting) |
