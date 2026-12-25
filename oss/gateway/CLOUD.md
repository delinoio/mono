# Delino Gateway Cloud

Choose **hosted inference** to send requests through Delino with your own provider credentials. Choose **Hybrid** to run inference at your installation and manage policy from Cloud. Both use the same `delino-gateway` command. In this preview you pay the provider directly. Cloud adds no fees.

## Sign in

Set `DELINO_GATEWAY_LOGTO_ENDPOINT` to the shared Logto tenant origin and `DELINO_GATEWAY_LOGTO_APP_ID` to the Gateway native application ID supplied by your administrator. The application needs device authorization, offline access and the `gateway:manage` permission for `https://gateway.api.delino.io`.

To stay signed in, save the login. Later `cloud` commands use it and refresh the access token automatically.

```bash
delino-gateway cloud login --save
delino-gateway cloud whoami
```

The CLI stores the login in the OS keychain or, without one, in a [private file](cmd/delino-gateway/README.md#sign-in). It saves your first workspace as the default for `cloud rpc`. Pass `--workspace` to `cloud login --save` or to a command to select another one. If a command reports that the login is no longer valid, sign in again. Run `delino-gateway cloud logout` to revoke and delete the login. `DELINO_GATEWAY_CLOUD_TOKEN` wins over a saved login.

To keep the token in the current shell only, run the following examples in Bash with `jq` installed. Disable shell tracing. Follow the prompt in your browser. The command sends the sign-in instructions to stderr and returns the access token on stdout. Capture the token without printing it.

```bash
DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
export DELINO_GATEWAY_CLOUD_TOKEN
```

Sign in again after expiry. Run `unset DELINO_GATEWAY_CLOUD_TOKEN` when finished. Manage your account at [Delino Accounts](https://accounts.delino.io).

## Hosted inference

The first directory request creates your private workspace. Use the workspace ID on subsequent calls. This example sets up a free Mock route and sends one native request.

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
