# Gateway Cloud

Gateway Cloud is a hosted preview of Delino Gateway. It has two modes:

- **Hosted inference:** Delino runs the gateway. Your applications send requests to `https://gateway.api.delino.io`, and you supply your own provider keys.
- **Hybrid:** Your own installation handles the requests. You publish its policy in Gateway Cloud, which receives its status and total usage.

You pay the model providers directly. Gateway Cloud also charges 0.1 credit for each successful model request in hosted inference, so [link a billing account](/guide/accounts-billing#set-up-billing) before you send requests to a provider. Mock requests and Hybrid are not charged.

You need a [Delino account](/guide/accounts-billing/account).

## Use the web console {#console}

1. Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically. Open [Gateway Cloud](https://console.delino.io/products/gateway), which starts on **Overview** in your personal organization. To work with a team, select its organization in Delino Console first, and open Gateway Cloud there. Opening Gateway Cloud creates no workspace, so a Gateway admin first creates a team under **Access**, which also creates its `Default` workspace.
2. Add a provider, a provider key and an alias. The pages are the same as in your own installation's console, except for the features that [Gateway Cloud does not have](#differences).
3. Issue a virtual key. **Overview** shows the base URL for the SDKs.
4. To use several of your own subscriptions, open **Accounts**. **Models** shows large price changes that are waiting for your decision.

Use the **Installations** page to register and manage installations for [Hybrid](#hybrid).

The console has no **Health** or **Configuration** page yet, and it cannot create service tokens. For alerts, the audit log, the [workspace configuration](/guide/gateway/configuration) and [service tokens](#service-tokens), use the command-line tool.

The next sections describe the same tasks with the command-line tool.

## Prepare the command {#before-you-start}

- [Install the archive or the image](/guide/gateway/installation) of `delino-gateway` version 0.7.0 or later.
- Get the sign-in endpoint and the application ID for the preview from the administrator who gave you access. The command has no default for these values.
- Install `jq`. The examples are for Bash.

## Sign in with the command {#sign-in}

1. Set the sign-in values and the organization ID for Gateway Cloud.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Start the sign-in. The command shows a web address and a code. Open the address, sign in and enter the code.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

The command [saves the login](/guide/gateway/cli#saved-login) and your first workspace for later `cloud` commands. It renews the access token automatically. To revoke and delete the login, run `delino-gateway cloud logout`.

Versions later than 0.7.4 cannot renew a login that an earlier version saved in the operating system's keychain. After you upgrade, run `delino-gateway cloud login --save` again.

To keep the token only in the current terminal instead, use this command:

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

This token is valid only for a short time. When a command reports `unauthenticated`, sign in again. When you finish, run `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Use hosted inference {#hosted}

1. Get the ID of the workspace you created in Gateway Cloud.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Add a mock provider and an alias:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Issue a virtual key, and send a request:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

To use a real provider, follow [Providers and keys](/guide/gateway/providers) with `cloud rpc` and `--workspace`. Set [limits](/guide/gateway/policies) before you issue keys. For applications, use the base URL `https://gateway.api.delino.io/v1` for OpenAI SDKs, and `https://gateway.api.delino.io` for the Anthropic and Google SDKs.

These commands also work with Gateway Cloud:

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` connects [your own subscriptions](/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` configures [Claude Code, Codex or OpenCode](/guide/gateway/applications#coding-agents).
- `delino mcp install <client> --cloud` lets an [AI agent](/guide/gateway/ai-agents) operate your workspace.

The CLI does not use `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` or `DELINO_GATEWAY_URL` for `cloud` commands. Name the workspace with `--workspace`, or use the workspace of the saved login.

### Differences from your own installation {#differences}

- A real provider must require a key, and its base URL must have an HTTPS origin that Delino approved. For another origin, `provider.set` fails with `permission_denied`. By default, the origins of all presets with a public base URL are approved. A provider on your own network is not available.
- Supply the provider key in `Secret`. References to secret stores are not available.
- You can create teams, workspaces and [service tokens](#service-tokens). The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.
- These features are not available: backup and restore, agent runs, scheduled key rotation, webhooks, public status, provider statements and OIDC sign-in.
- You can change the entire [workspace configuration](/guide/gateway/configuration) with `config.preview`, `config.apply`, `config.history` and `config.rollback`. Each provider in it must be a mock provider, or use an approved origin and require a key. `config.import` removes other endpoints and reports a warning.
- `Health.ProbeInterval` must be 0 or at least one minute. Without probes, an [unhealthy model](/guide/gateway/routing#health) recovers only through a later request.
- A `CIDRs` [access rule](/guide/gateway/policies#access) compares the IP address of your client.
- A monitoring rule cannot have a `Destination`. Read the [recorded alerts](/guide/gateway/monitoring#recorded-alerts) with `monitor.get`, and provider health with `status.get`.

Request details stay for 30 days. Usage records and audit entries stay for 365 days.

### Give a program its own access {#service-tokens}

The `cloud login` token is valid only for a short time. For an AI agent or another program, create a service token for one workspace. Include only the permissions that the program needs. This example is valid for 30 days:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

On macOS, use `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` for the first line.

The `service.json` file contains the token. Move `Token` to the program's secret manager as `DELINO_GATEWAY_CLOUD_TOKEN`, and delete the file.

- If the program has its own user account on a computer, it can [save the token](/guide/gateway/cli#saved-login) with `delino-gateway cloud login --token --save` instead.
- `Scope` is the ID of a team or a workspace. `ExpiresAt` is optional and at most 365 days away.
- `Permissions` can contain `view`, `use`, `manage` and `manage_keys`. A program that connects accounts or changes pools needs `manage_keys`. To check a new account and show its status, it also needs `view`. To issue a virtual key, it needs `manage` and `use`.
- The token works with `cloud rpc`, and with the `account`, `setup` and `delino mcp` commands when you add `--cloud`. It cannot run inference, change Hybrid installations, or create teams, workspaces or other service tokens.
- `identity.list` shows the active service accounts in `Services`. To revoke one, use `service.revoke` with its `ID`. Virtual keys that the account issued for itself stop working at the same time.

## Manage your installation with Hybrid {#hybrid}

With Hybrid, your installation still handles all requests and keeps the provider keys. It opens the connection to Gateway Cloud, so you do not need to allow inbound access.

### Connect an installation

1. Configure the providers, the provider keys and the routes in your installation. Keep the [local management session](/guide/gateway/cli#session) in `DELINO_GATEWAY_TOKEN` and `DELINO_GATEWAY_WORKSPACE`, and the cloud token in `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Register the installation. The name identifies it for people and can have up to 128 bytes. Each of your installations needs its own name until you revoke it. Gateway Cloud also limits the number of installations for each account, including revoked ones.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publish the current configuration as the first version. The document is a JSON object with one entry for each workspace. The expected version is 0 the first time you publish.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   If the installation has more than one configured workspace, include all of them in the same object. Before you publish, make sure that names, URLs and mock responses contain no secrets and no customer data.

4. Move two values from `registration` to the installation's secret manager: `.credentials.token` as `HYBRID_TOKEN`, and `.credentials.signingKey` as `HYBRID_SIGNING_KEY`. Gateway Cloud does not show them again. Then run `unset registration`.
5. Set `HYBRID` on every process of the installation, and restart it. `Validity` is in nanoseconds: this value is five minutes.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Check the connection. `Serving` must be `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   The console shows the same data on the **Hybrid** tab of **Access**. Only the installation owner can see it.

### Change the policy

1. Read the current version and policy:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Edit the whole policy and publish it with the current version number:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

The installation checks the new version within a few seconds and applies it. If another person published in the meantime, the command fails with `failed_precondition`. Read the policy again.

While Hybrid is active, the installation refuses local changes to providers, aliases, policies and the configuration, as well as restores. Provider keys, virtual keys and roles stay local, and you can change them.

Gateway Cloud cannot add or change a provider. The providers in the published policy must be the same as in the installation. To change a provider:

1. Remove the three `HYBRID` settings from the installation, and restart it.
2. Change the provider locally.
3. Publish the new configuration.
4. Restore the settings, and restart the installation again.

### Loss of the connection

Each successful sync extends the policy for five minutes, or for the shorter `Validity`. If the connection breaks, the installation keeps using the last policy until this time runs out. Then it refuses all requests with status 403, and `GET /readyz` returns 503. It accepts requests again when a sync succeeds.

### See the status and the usage

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

The result contains the last reported status, its time in `reportedUnix`, and hourly usage for up to 168 hours. A status can be old, so check its time. For older usage, add the oldest returned hour in Unix seconds after the installation ID.

If delivery of a report fails several times, the installation holds the report. Fix the problem, and then use **Retry delivery by ID** on the **Hybrid** tab, or `hybrid.replay` with the `ID` from `HeldIDs`.

### What Gateway Cloud receives {#hybrid-data}

- The published configuration.
- The status: policy version, last sync, expiry, serving state, sync failure and the number of held reports.
- Hourly usage of the whole installation: requests, input tokens, output tokens and cost. In versions later than 0.7.4, the installation sends the usage of an hour at least five minutes after the hour ends.

It does not receive prompts, responses, provider keys, virtual keys or the usage of individual keys or customers.

### Rotate or revoke the connection

- `delino-gateway cloud rotate "$installation" --json` replaces the token and the signing key. The old values stop working immediately, so put the new values on every process before the current policy expires.
- `delino-gateway cloud revoke "$installation"` ends the registration permanently. The installation can keep using the last policy for up to five minutes. To use the installation without Gateway Cloud, remove the `HYBRID` settings and restart it. It keeps the last policy as its local configuration.

## Next steps

- [Security and data](/guide/gateway/security) compares what each mode stores.
- [Command reference](/guide/gateway/cli) lists the cloud commands.
