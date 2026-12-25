# Delino Gateway

Delino Gateway is a self-hosted AI gateway. Your applications call one endpoint with a workspace key and a model alias. You can change the model, the provider or the credentials behind an alias without a change to your applications.

**Delino Gateway is a development preview.** Start with a mock provider, and read the [operator guide](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md) before you enable a provider that charges you.

## Install the gateway

1. Open the [Delino Gateway releases](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).
2. Download `delino-gateway-v<version>-linux-<arch>.tar.gz` for `amd64` or `arm64`.
3. Compare the file with its entry in `SHA256SUMS`.
4. Extract the archive, and put `delino-gateway` on your `PATH`.

The executable includes the server, the command-line tool and the web console.

## Start the gateway

You need a dedicated PostgreSQL database and a database role that can create tables.

1. Set `DATABASE_URL` to the connection URL of the database.
2. Create an installation key with `openssl rand -base64 32`, and set it as `MASTER_KEY`. Keep the key in a secret manager. If you lose it, you cannot read the stored data.
3. Create the owner and start the server. The password must have 12 to 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. Open `http://127.0.0.1:8080` and sign in to the web console.

Before you permit remote access, put a TLS endpoint in front of the gateway.

## Send a test request

This example uses a mock provider, so it needs no provider account and has no cost. It needs `curl` and `jq`.

1. In a second terminal, sign in and keep the session in environment variables:

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Add the mock provider, the alias `coding` and a workspace key:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. Call the alias through the OpenAI-compatible endpoint:

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

The console shows the request, the selected model and the provider attempts.

## Connect a provider

The gateway accepts the native request formats of OpenAI, Anthropic and Gemini. To use a real provider, register its endpoint and credential, set the spending limits, and then replace the mock route of the alias. The [provider setup](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider) gives the commands. A call to a real provider can cause charges from that provider.

## Use Gateway Cloud

Delino Gateway Cloud is a hosted preview with two modes:

- **Hosted inference:** Delino runs the gateway, and you supply your own provider credentials.
- **Hybrid:** Your installation runs the requests, and you manage its policy from Gateway Cloud.

You pay the model provider directly. Gateway Cloud adds no fees during the preview. See the [Gateway Cloud guide](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md) for the setup.
