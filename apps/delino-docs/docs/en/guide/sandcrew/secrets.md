# Credentials and secrets

A vendor credential lets the agent use a model. Session secrets are optional environment variables for other services. Neither is a place to store a value that code in the sandbox must not read.

## Choose a vendor credential

Open **Settings** → **Your vendor credentials** in the right organization. Select **Set** for the vendor, choose the kind and save the value.

- **Claude Code:** Supply an API key or the token from `claude setup-token`.
- **OpenAI Codex:** Supply an API key or choose an `auth.json` file. The file must contain a JSON object no larger than 64 KiB. Valid JSON does not guarantee that the vendor accepts the login.

Your credential takes precedence over the organization's credential for that vendor. If you delete yours, new sessions use the shared one if it is usable. Owners and SandCrew admins can set one credential per vendor in **Organization settings**. Share a credential only if you trust every member who can use it.

For OpenAI Codex, an organization can share an API key. You can use an `auth.json` sign-in file in **Your vendor credentials**. If your organization previously shared an `auth.json` file, add your own Codex credential before starting a new session. Owners and SandCrew admins can delete the old file in **Organization settings** or replace it with an API key. Already-started sessions keep the file they received.

SandCrew does not show saved values again. Use **Replace** to change a value. Changing a vendor credential does not revoke the one a running session received. If it leaks, revoke it with the vendor and replace it before starting a new session.

## Pass a secret to one session

1. In **Settings** → **Session secrets**, select **Add secret**. Choose a name such as `PROJECT_READ_TOKEN` and paste a short-lived value with only the access the task needs.
2. In **New session**, select the secret. None are selected by default. Refer to the variable by name in the prompt. Do not paste the value into chat or ask the agent to print it.
3. When finished, revoke the value at its source. Delete the saved secret if you no longer need it. If the agent process must restart on resume, it gets current values for the selected secrets and skips deleted ones.

You can save 100 secrets per organization for your own use. Names must be unique and contain 1 to 128 ASCII letters, digits or underscores. Do not start with a digit or `SANDCREW_`, or use a reserved agent variable. Each value allows 32 KiB and no NUL character. Selected names and values together allow 192 KiB. If the full launch request exceeds 256 KiB, select fewer or smaller secrets.
