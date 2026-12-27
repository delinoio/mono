# Quickstart

This procedure starts a gateway on your computer and sends a request through a mock provider. A mock provider returns a fixed response, so you don't need a provider account and it costs nothing.

## Before you start

- [Install](/guide/gateway/installation) `delino-gateway`.
- Install `curl` and `jq`.
- Prepare an empty PostgreSQL database. For a test, a container is enough:

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  This database accepts connections without a password. Use it only for this test.

The commands on this page use Bash.

## Start the gateway

1. In the first terminal, set the database URL and a new installation key:

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   Keep this terminal open. If you start the gateway again with another key, it cannot read the database.

2. Create the owner. The password must be 12 to 1024 bytes long.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. Start the server:

   ```bash
   delino-gateway serve
   ```

   The terminal shows `gateway started address=127.0.0.1:8080`.

## Configure a mock model in the console

1. Open `http://127.0.0.1:8080`. Sign in with `owner@example.org` and your password. The **Overview** page opens.
2. Open **Providers**, and select **Add mock provider**. Enter the name `demo`, and select **Add mock provider**.
3. Open **Aliases**, and select **Bind alias**. Enter these values, and select **Bind alias**:

   | Field                       | Value     |
   | --------------------------- | --------- |
   | **Alias name**              | `coding`  |
   | **Provider name**           | `demo`    |
   | **Upstream model**          | `demo-v1` |
   | **Context limit in tokens** | `8192`    |
   | **This model is free**      | Selected  |

4. Open **Virtual keys**, and select **Issue virtual key**. Enter the name `local-demo`, and select **Issue virtual key**.
5. The **Copy your token now** dialog shows the token. Copy it, because the gateway does not show it again.

The next section does the same with the command-line tool. Use only one of the two methods.

## Configure a mock model with the CLI

1. In a second terminal, sign in. The commands keep the session in environment variables.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Add the provider and the alias. Each command prints the saved object.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. Issue a virtual key and keep the token in a variable:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   If you created the key in the console, use this command instead, and paste the token:

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## Send a request

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

The mock provider answers:

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

The response names the model `demo-v1`, although the application sent `coding`.

## Examine the request

In the console, open **Requests** and select the request. The page shows the alias, the selected model, the status and each attempt.

With the CLI, list the requests:

```bash
delino-gateway rpc request.list
```

The request also appears in the metrics as mock traffic. **Usage** stays empty because the gateway does not record usage or cost for mock requests.

## Change the model without changing the application

Bind the same alias to another model, and send the same request again:

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

The response now contains `"model":"demo-v2"`.

## Clean up

1. A session expires after 12 hours. To end your sessions earlier, select **Sign out** in the console. For the session in the second terminal, use `delino-gateway rpc session.list` and `session.revoke`.
2. Clear the credentials from the terminal:

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. In the first terminal, press Ctrl+C to stop the server.
4. If you used the test database, remove it:

   ```sh
   docker rm -f gateway-db
   ```

## Next steps

- [Providers and keys](/guide/gateway/providers) connects a real provider.
- [Connect an application](/guide/gateway/applications) shows the SDK settings.
- [Connect a coding agent](/guide/gateway/applications#coding-agents) configures Claude Code, Codex or OpenCode.
- [Policies and budgets](/guide/gateway/policies) sets limits before you spend money.
