# SandRun

SandRun runs GitHub Actions jobs, coding-agent sessions and dev sessions on the devices of an OwnSand organization. Each job or session gets a new sandbox. SandRun deletes the sandbox when the work ends.

## Types of work

| Work                | How it starts                                                                     |
| ------------------- | --------------------------------------------------------------------------------- |
| GitHub Actions jobs | A workflow job uses the label of a runner profile.                                |
| Agent sessions      | Claude Code, Cursor or Devin requests a runner for a session.                     |
| Dev sessions        | A member or a coding agent creates a sandbox to build and test on another system. |

All work waits in one queue. When a device has free capacity, SandRun starts the request with the highest priority first.

SandRun has these limits in this version:

- Runners use Linux or macOS. Windows runners are not available.
- GitHub Actions jobs need a GitHub organization on github.com. Repositories of personal accounts are not supported.
- Agent sessions need a vendor plan that includes self-hosted runners. OpenAI Codex sessions are not available.

## Prepare a sandbox image

The Linux base image that you build for OwnSand is too small for SandRun work. Your runners need an image with more software:

- **GitHub Actions jobs and agent sessions:** Use a Linux distribution with a package manager, `curl` or `wget`, `tar` and `sha256sum`. SandRun installs the runner program when a runner starts.
- **Dev sessions:** Install the tools that your project needs to build and test.

First, [supply a larger Linux image](/guide/ownsand). Then create a sandbox, install the tools in it, save a snapshot and make a template from the snapshot. When you create a runner profile, select **OwnSand template** as the source and enter the template ID.

## Set up SandRun

1. [Add a device to OwnSand](/guide/ownsand). In the OwnSand console, create a key in **API keys**.
2. Sign in to the [SandRun console](https://sandrun.delino.io) and create an organization.
3. Open **Integrations** and select **Link OwnSand**. Enter the OwnSand organization ID and the API key.
4. On the same page, select **Connect GitHub** for GitHub Actions jobs, or **Create agent integration** for agent sessions. Dev sessions need neither.
5. Open **Runner profiles** and create a profile. It sets the type of work, the operating system, the resources and the priority.

## Run a GitHub Actions job

The label of a profile is `sandrun-` and the profile name. For a profile with the name `linux-build`, use this label in the workflow:

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Use only one SandRun label for each job. You can add `self-hosted`, but SandRun ignores a job that has other labels.

## Use a dev session

1. Create a runner profile for dev sessions.
2. In the SandRun console, create a personal key in **API keys**. The key works only for dev sessions.
3. Install the [SandRun CLI](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true), and give it the key:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. Create a session, copy the current directory into it and run a command:

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. Download the results that you need, and delete the session:

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## Connect a coding agent

The SandRun CLI includes an MCP server. With it, a coding agent on your computer can create dev sessions, copy files and run commands on another operating system. Start the agent from a shell that has `SANDRUN_API_KEY`, and add this server to the MCP configuration of the agent:

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

The file name and the format of the configuration depend on the agent.

## Costs

SandRun does not charge you in this version. OwnSand charges its usual [usage prices](/guide/accounts-billing) for the sandboxes that SandRun creates.
