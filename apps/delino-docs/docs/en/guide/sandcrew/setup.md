# Set up SandCrew

Use one organization for the device, runner profile and session. SandCrew asks SandRun for a dev session. SandRun uses OwnSand capacity without a member copying an OwnSand API key.

## Prepare the organization

1. In [Delino Console](/guide/getting-started/console), select your personal organization or create a team. The owner grants **SandCrew** access to each user. Grant product admin access to the people who manage SandCrew settings. A session user does not need permission to browse the team's devices.
2. Have an OwnSand administrator [link billing and add a device](/guide/ownsand/quickstart). Check that it is online and has capacity for the guest you need.
3. In SandRun, [create a runner profile](/guide/sandrun/profiles) for **Dev session** with a Linux or macOS guest and no maximum lifetime. Windows guests do not support the required outbound-only network. A GitHub Actions profile cannot run a session.
4. As the owner or a SandCrew admin, open **Organization settings** in SandCrew. Under **Allowed runner profiles**, select the profile and save. No profile is allowed by default.

## Connect an agent

In **Settings**, add [your vendor credential](/guide/sandcrew/secrets), or ask a SandCrew admin to set a shared credential under **Organization settings**. Open **New session** and select that vendor. Check that the profile is available and that the form no longer asks for a credential.

SandCrew has no separate Delino usage charge. The organization pays for [OwnSand usage](/guide/accounts-billing/prices). Check the terms of the vendor account you supply for model costs.

## Set idle and retention limits

In **Organization settings**, set the pause delay to a whole number of minutes from 1 to 1,440 (default 10). Set paused-session retention to 1 to 365 whole days (default 30) or **Unlimited**. The delay starts when the agent waits for input, not while it works.

Shortening retention can end an existing pause sooner. Extending it does not necessarily move a deletion time already shown. Check the session list and [save work before that time](/guide/sandcrew/sessions).
