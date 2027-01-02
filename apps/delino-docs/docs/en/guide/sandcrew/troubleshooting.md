# Troubleshoot SandCrew

## No runner profile is available

Check the organization and ask the owner or SandCrew admin to [allow an eligible profile](/guide/sandcrew/setup). If the profile shows as missing, remove it from the allowed list and select an existing one. If your choice disappeared while you edited the form, choose again before starting.

## The agent cannot start

- **Missing credential:** Check the selected vendor in **Settings**. A personal credential overrides a working shared one. Replace an expired credential or delete it to use the shared one.
- **Agent options did not load:** Retry the lookup or start with the vendor defaults.
- **Session limit reached** (`resource_exhausted`): Save needed work, delete an unused session or ask an administrator to review the limit.
- **No reply after starting:** Check **My sessions** first. Retry the same values in the same form. Changing the fields can create another session.

## The session is not advancing

**Queued** means the session is waiting for a matching device. Ask the team to check capacity and the [profile's queue limits](/guide/sandrun/queue). If the initial wait expires, start a new session. If a resume wait expires, the session stays paused. Select **Resume again** when capacity returns on the original device.

**Disconnected** means the device is temporarily offline. Wait for it to reconnect. If SandCrew reports a lost device or a failed restore, the session has ended. [Start from its transcript](/guide/sandcrew/sessions) and recover your files from the place you saved them.

## Get help

If the problem continues, email [support@delino.io](mailto:support@delino.io). Include the session ID, the error message and the steps that led to the problem. Do not include credentials, secrets or prompts. See [Get help](/guide/getting-started#get-help) for general reporting guidance.
