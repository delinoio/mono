# Work in DeliDev

The sidebar holds **Inbox**, **Sessions**, **Workflows**, **Compute**, **Environments**, **Workspace Admin**, **Account & Billing** and **Settings**. Press `⌘K` or `Ctrl+K` to search for a view or an organization.

## Handle the Inbox

**Inbox** collects what needs you in the selected organization:

- SandCrew sessions that need input, are pausing or have paused. Open a session to answer it, or resume a paused one.
- SandFlow approval steps. Select **Approve** or **Reject**.
- Failed or expired SandRun requests.
- Organization invitations. Paste an invitation ID or link to accept it.

## Answer an agent

**Sessions** shows only your sessions. Select **New session**, choose Claude Code or OpenAI Codex, an allowed runner profile and the permissions, and enter the first message. **Auto-approve** is selected at first. Choose **Ask before tools run** to answer each permission request yourself. [Check what the sandbox can read](/guide/sandcrew/secrets) first. If there is no runner profile, use the [SandCrew setup guide](/guide/sandcrew/setup).

Open a session to read messages, check tool calls and file changes, and answer pending permission requests. Send a message or a decision to [resume a paused session](/guide/sandcrew/sessions). **Stop** also works while an agent waits for permission.

## Run a local agent {#local-agents}

The desktop app can run a coding agent that is installed on your computer, with that agent's own login. You do not need to sign in to Delino. Open **Sessions** and select **Local agents**, or select **Use local agents without signing in** on the sign-in screen. Add an allowed folder, choose an [agent that BYOA supports](/guide/byoa/agents), enter the task and select **Run locally**. Answer the agent's permission requests in the app.

## Check a run

Open **Compute** to see SandRun requests, including ended ones. To cancel a queued request, select **Cancel request** and confirm. This stops SandRun from assigning a runner. For a GitHub Actions job, cancel the job in GitHub too. See [Manage the queue](/guide/sandrun/queue). **Compute** also manages dev sessions, runner profiles, integrations and API keys.

## Manage a sandbox

Open **Environments** to manage devices, [OwnSand sandboxes](/guide/ownsand/sandboxes), snapshots, templates, enrollment tokens and API keys. Pause a running sandbox or resume a paused one. Manage a coding session from **Sessions**, not from the sandbox list.

## Run a workflow

Open **Workflows** to create and run [SandFlow workflows](/guide/sandflow), follow the steps of each run, approve or reject a waiting step and add to the workflow memory.

## Manage your team and billing

**Workspace Admin** manages members, invitations, team settings, SandCrew credentials and secrets, and the SandCrew policy. Only the owner can change [product access](/guide/getting-started/console). DeliDev does not email invitations: copy the invitation ID and send it to your teammate. **Account & Billing** manages your profile and [billing accounts](/guide/accounts-billing), including the subscription, top-ups and invoices.

## Find a missing view or organization

If a view is missing from the sidebar, you cannot use that product in the selected organization. Switch organizations or ask the owner for the [product grant](/guide/getting-started/console). If an organization is missing, check which account you signed in with.
