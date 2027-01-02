# Delino Gateway Cloud

Choose **hosted inference** to send requests through Delino with your own provider credentials. Choose **Hybrid** to run inference at your installation and manage policy from Cloud. Both use the same `delino-gateway` command. In this preview you pay the model providers directly. Gateway Cloud also charges 0.1 credit for each successful model request in hosted inference, so link a billing account in [Delino Accounts](https://accounts.delino.io) before you send requests to a provider. Mock requests and Hybrid are not charged.

## Web console

Sign in to [Delino Console](https://console.delino.io) with your Delino account and open [Gateway Cloud](https://console.delino.io/products/gateway). The link opens your personal organization. To work in a team organization, select it in Delino Console first.

Opening Gateway Cloud creates no workspace. A Gateway admin creates the first team and workspace under **Access**. Then add a provider, a provider key and an alias, and issue a virtual key. **Overview** shows the SDK base URL. Use **Accounts** to pool your own subscriptions and see what is left in each one. Use **Installations** to manage Hybrid.

The console has no **Health** or **Configuration** page and cannot create service tokens. Use the command for those tasks. The sections below describe how to work with the command.

## Sign in with the command

Set `DELINO_GATEWAY_LOGTO_ENDPOINT` to the shared Logto tenant origin and `DELINO_GATEWAY_LOGTO_APP_ID` to the Gateway native application ID supplied by your administrator. The application needs device authorization, offline access and the `gateway:manage` permission for `https://gateway.api.delino.io`.

Also set `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` to the UUID of your organization before you sign in. The command sends it with the requests that use your own sign-in, including Hybrid management. A [service token](#give-an-agent-its-own-access) does not need it.

To stay signed in, save the login. Later `cloud` commands use it and refresh the access token automatically.

```bash
delino-gateway cloud login --save
delino-gateway cloud whoami
```

The CLI stores the login in the OS keychain or, without one, in a [private file](../../cmds/delino-gateway/README.md#sign-in). It saves your first workspace as the default for `cloud rpc`. Pass `--workspace` to `cloud login --save` or to a command to select another one. If a command reports that the login is no longer valid, sign in again. Run `delino-gateway cloud logout` to revoke and delete the login. After you upgrade from version 0.7.4 or earlier, sign in again if your login is in the OS keychain, because newer versions cannot renew it. `DELINO_GATEWAY_CLOUD_TOKEN` wins over a saved login.

To keep the token in the current shell only, run the following examples in Bash with `jq` installed. Disable shell tracing. Follow the prompt in your browser. The command sends the sign-in instructions to stderr and returns the access token on stdout. Capture the token without printing it.

```bash
DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
export DELINO_GATEWAY_CLOUD_TOKEN
```

Sign in again after the token expires. Run `unset DELINO_GATEWAY_CLOUD_TOKEN` when finished. Manage your account at [Delino Accounts](https://accounts.delino.io).

## Give an agent its own access

The access token from `cloud login` is short-lived. For an AI agent or another program, issue a service token for one workspace. Select only the permissions that the program needs from `view`, `use`, `manage` and `manage_keys`. `ExpiresAt` is optional and at most 365 days away.

```bash
workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
jq -n --arg scope "$workspace" --arg expires "$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage","manage_keys"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

On macOS, use `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` for the expiry. The file contains the token. Move `Token` to the agent's secret manager as `DELINO_GATEWAY_CLOUD_TOKEN` and delete the file. The token works only in its workspace, with `delino-gateway cloud rpc`, and with `delino-gateway account`, `delino-gateway setup`, and `delino mcp` when you add `--cloud`. It cannot create teams, workspaces or other service tokens, change Hybrid installations or run inference. Find active service accounts under `Services` in `identity.list`. Revoke one with `service.revoke` and its `ID`. Keys that the account issued for itself stop when it does. Revoke keys with another `Owner` separately with `key.revoke`.

An agent that has its own user account on a computer can save the token instead of using a variable. Pipe it in from your secret manager or from the file.

```bash
jq -er '.Token' service.json | delino-gateway cloud login --token --save
delino-gateway cloud whoami
```

The CLI checks the token with Cloud and saves its workspace as the default for `cloud rpc`. A token without the `view` permission cannot show its workspace, so add `--workspace` to `cloud login`. The token replaces an earlier saved Cloud login. `cloud logout` deletes the saved token but does not revoke it.

## Hosted inference

First create a team and a workspace in the [web console](#web-console). The following example reads the ID of your first workspace, sets up a free Mock route and sends one native request.

```bash
workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
printf '%s\n' '{"Name":"demo","Mock":true}' |
  delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
  delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
issued="$(delino-gateway cloud rpc key.issue --workspace "$workspace" --json)"
virtual_key="$(printf '%s\n' "$issued" | jq -er '.Token')"
(
  unset DELINO_GATEWAY_CLOUD_TOKEN
  OPENAI_API_KEY="$virtual_key" python3 - <<'PY'
from openai import OpenAI

client = OpenAI(base_url="https://gateway.api.delino.io/v1", max_retries=0)
print(client.chat.completions.create(
    model="coding", messages=[{"role": "user", "content": "Hello"}]
).choices[0].message.content)
PY
)
unset virtual_key
printf '%s\n' "$issued" | jq '{KeyID}' |
  delino-gateway cloud rpc key.revoke --workspace "$workspace" --input -
unset issued
```

Install the OpenAI Python SDK before running this example. For a paid route, follow the [provider setup](README.md#connect-an-authorized-provider) with `cloud rpc` and `--workspace`. Use an approved HTTPS origin and set `RequiresKey` to true. Send your provider credential in the `Secret` field of `credential.set` through stdin. Local secret references are unavailable. Check model prices and limits before issuing keys. Use `cloud rpc usage.get` and `cloud rpc request.list` with the workspace ID to review costs and request IDs.

An AI agent can operate your workspace with the [MCP server](../../cmds/delino-gateway/README.md#let-an-ai-agent-operate-the-gateway). Run `delino mcp install claude-code --cloud` after `cloud login --save`. With your own sign-in, the client must pass `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` on to the server. To connect your own subscriptions, run [`delino-gateway account connect SERVICE --name NAME --pool POOL --cloud`](../../cmds/delino-gateway/README.md#connect-your-own-ai-accounts).

Run `cloud rpc action.describe` to list the actions with their input schemas. `Available` shows whether the hosted service supports an action. Send `{"Action":"alias.set"}` as input to see one action.

To connect Claude Code, Codex or OpenCode 2, run `delino-gateway setup CLIENT --cloud --model ALIAS --issue-key` with the saved login or the token from [Sign in](#sign-in-with-the-command), or with a service token that has `manage` and `use`. A key that a service account issued stops when that account does. Add `--workspace ID` to select a workspace other than the saved login's. Without a saved login, add it if you have more than one workspace. See [coding agents](OPERATIONS.md#coding-agents) for the alias requirements.

You can also manage the complete workspace document with `config.preview`, `config.apply`, `config.history` and `config.rollback`, as in the [configuration guide](OPERATIONS.md#workspace-configuration-and-migration). Each provider in the document must be Mock or use an approved origin with `RequiresKey`. Set `Health.ProbeInterval` to zero or at least one minute. `config.import` drops endpoints that are not approved and reports a warning.

To use several of your own subscriptions through one alias, follow [Pools of your own accounts](OPERATIONS.md#pools-of-your-own-accounts) with `cloud rpc ACTION --workspace "$workspace"`. The hosted service accepts every service with a public base URL and does not accept `Ref`. Only your own virtual keys can use an owned account, even in a workspace with other people. `account.usage` shows the [plan windows and the value of your usage](OPERATIONS.md#plan-windows-and-usage).

For alerts, call `monitor.configure` with rules that have no `Destination` and read them with `monitor.get` under `Alerts`. Webhooks and a public status page are unavailable. Use `status.get` to check your providers' health. See [alerts](OPERATIONS.md#alerts-and-delivery) for the rule fields.

## Hybrid

First configure the providers, credentials and routes locally. Keep the [local management session](README.md#route-a-call-without-a-provider-account) separate from Cloud. The example below assumes one configured workspace. It registers the installation and publishes its current settings without copying the provider credentials.

```bash
registration="$(delino-gateway cloud register edge --json)"
installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
delino-gateway rpc config.get --json |
  jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' |
  delino-gateway cloud publish "$installation" 0 --input -
```

For multiple workspaces, combine all configured workspaces in one JSON object keyed by local workspace ID. Review the settings before upload. Keep secrets and customer data out of route names, URLs and Mock responses.

Each of your installations needs its own name until you revoke it. If you register a name again, the command fails with `already_exists` and creates nothing. Use `cloud rotate ID` to replace lost credentials. Cloud also limits the number of installations for each account, including revoked ones. At that limit, registration fails with `resource_exhausted`. Cloud also stores a limited number of events for each installation. See [Hybrid recovery](OPERATIONS.md#hybrid-installations) if an installation holds its deliveries.

Transfer the returned `.credentials.token` and base64 `.credentials.signingKey` to the installation's secret manager as `HYBRID_TOKEN` and `HYBRID_SIGNING_KEY`. These values are available only once. Clear `registration` from the shell. Set `HYBRID` to the following JSON with your installation ID and restart the installation.

```json
{
  "Endpoint": "https://gateway.api.delino.io",
  "InstallationID": "<installation ID>",
  "Validity": 300000000000,
  "MaxAttempts": 8
}
```

Check local readiness and `delino-gateway rpc hybrid.status`. Run `delino-gateway cloud list` to find your installations. Use `delino-gateway cloud get "$installation" --json` to inspect the published policy, last reported status and hourly usage. A reported status can be stale. Check its receipt time and lease expiry. To see older usage, pass the oldest returned hour in Unix seconds after the installation ID.

For an update, run `delino-gateway cloud publish "$installation" VERSION --input policy.json` with the current version and complete policy. The local registry must still match. Use `cloud rotate ID` to replace both credentials, then update every local replica. Use `cloud revoke ID` to permanently stop renewals and event deliveries. The last policy can remain active for up to five minutes. See [Hybrid recovery](OPERATIONS.md#hybrid-installations).

## Support

To report a problem with Gateway Cloud or Hybrid, email [support@delino.io](mailto:support@delino.io). Include the version, request IDs, expected and observed behavior, and a minimal reproduction with synthetic data. Exclude credentials, tokens, prompts and customer content.
