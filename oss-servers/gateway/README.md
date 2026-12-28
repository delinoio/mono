# Delino Gateway

Delino Gateway is a self-hosted AI gateway. Point an SDK at your installation and use a workspace key and a model alias. Operators can change the alias, rotate provider credentials and review attempts by Request ID without changing the application.

See [Delino Gateway Cloud](CLOUD.md) for hosted inference and optional Hybrid management.

**Development preview.** The gateway, CLI and web console ship in one executable. Start with Mock. Review the [v1 compatibility matrix and operational limits](OPERATIONS.md) before you enable a paid route. A provider listing alone does not guarantee API compatibility.

If you run OpenProxy, read the [transition guide](OPERATIONS.md#moving-from-openproxy) before installing Delino Gateway. This preview requires a new database and new credentials.

## Linux downloads

Choose a `delino-gateway@<version>` release from [GitHub Releases](https://github.com/delinoio/mono/releases?q=delino-gateway). Download `delino-gateway-v<version>-linux-<arch>.tar.gz` for `amd64` or `arm64` and compare its SHA-256 digest with the entry in `SHA256SUMS`. Extract the archive and put `delino-gateway` on your `PATH`.

For Docker, pull `ghcr.io/delinoio/mono/delino-gateway:v<version>`. Docker selects the architecture. The image runs `serve` by default on port 8080. Supply [installation settings](OPERATIONS.md#installation-and-environment) at runtime and use the same image with `bootstrap` for initial setup.

## Install with Docker Compose

This is the quickest way to install. You need Docker with Compose 2 or later and Bash. `init` writes a new `delino-gateway` directory with `compose.yaml`, a private `.env` that holds a random installation key and database password, and a `.gitignore` for `.env`. The installation contains PostgreSQL and the gateway image of the same version as the command. It listens only on `127.0.0.1`.

An AI agent can run the first block on the gateway host. The agent must not read `.env`.

```bash
delino-gateway init delino-gateway &&
  cd delino-gateway &&
  docker compose up -d --wait &&
  curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
```

A person then creates the owner once. Run this block in the same directory in a terminal and type a password of 12 to 1024 bytes. Disable shell tracing. The block shows neither the password nor the session.

```bash
IFS= read -rs -p 'Owner password: ' password
printf '\n'
printf '%s\n' "$password" |
  docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
unset password
```

Open <http://127.0.0.1:8080> and sign in. For remote access, put a TLS endpoint in front of the gateway.

**Keep a copy of `.env` in a secret manager, apart from database backups.** If you lose it, nobody can read the stored data again. `init` never replaces an existing file or key. If you run it again, it reports the files that exist. If only one of `compose.yaml` and `.env` is present, it stops and asks you to restore the other file. If the directory has a `.gitignore` that does not exclude `.env`, it stops before it writes a secret.

Without the executable, for example on macOS, run `init` from the [published image](#linux-downloads). Set `version` to the release that you selected.

```bash
docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
  "ghcr.io/delinoio/mono/delino-gateway:v$version" init delino-gateway
```

See the [command reference](../../cmds/delino-gateway/README.md#create-a-docker-compose-installation) for the options and the [operator guide](OPERATIONS.md#docker-compose-installation) for upgrades and backups.

## Start a local installation

To set up the database and the key yourself, use the `delino-gateway` executable on your `PATH`, a dedicated PostgreSQL database and a role that can create tables in it. To build from source with the web console, use Go 1.26.1 or later, Node.js 24.8 or later and pnpm 10.34.10. Run these commands at the repository root and put the Go installation directory for executables on your `PATH`.

```sh
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/gateway
go install -tags=gateway_console ./cmds/delino-gateway
```

The executable runs without Node.js. For the API and CLI alone, `go install ./cmds/delino-gateway` skips the console. In that build, use the CLI to sign in and skip the browser step below.

1. Set `DATABASE_URL` to your PostgreSQL connection URL. Generate a random 32-byte installation key once, for example with `openssl rand -base64 32`. Save it in a secret manager and inject it as `MASTER_KEY` on every gateway replica. Losing the key makes the stored state unreadable.
2. Run the following commands on the gateway host in Bash. Disable shell tracing. Use a password of 12 to 1024 bytes. Bootstrap creates an owner, organization, team and workspace once. The example discards the initial session output to avoid printing a credential.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '\n'
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

3. Open <http://127.0.0.1:8080> and sign in. For remote access, put a TLS endpoint in front of the gateway. Keep the database, master key and metrics endpoint private.

## Route a call without a provider account

In a second Bash terminal, use `jq` to capture a personal session. Keep the token out of logs. A service account can supply its own management token and workspace instead.

```bash
IFS= read -rs -p 'Owner password: ' password
printf '\n'
session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
unset password
DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
export DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE
unset session
```

Register a Mock provider and bind the alias `coding`. Issue a virtual key and inspect its policy. The gateway shows the token once. In this example, only the current shell and the SDK process need the inference credential.

```bash
printf '%s\n' '{"Name":"demo","Mock":true}' |
  delino-gateway rpc provider.set --input -
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
issued="$(printf '%s\n' '{"Name":"local-demo"}' | delino-gateway rpc key.issue --input - --json)"
printf '%s\n' "$issued" | jq '{Key:.KeyID}' | delino-gateway rpc policy.get --input -
virtual_key="$(printf '%s\n' "$issued" | jq -er '.Token')"
unset issued
```

With the OpenAI Python SDK installed, call the alias. The SDK receives only the workspace credential. Disable automatic retries while testing.

```bash
(
unset DELINO_GATEWAY_TOKEN
OPENAI_API_KEY="$virtual_key" python3 - <<'PY'
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8080/v1", max_retries=0)
reply = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(reply.headers["x-request-id"], reply.parse().choices[0].message.content)
PY
)
unset virtual_key
delino-gateway rpc request.list --json
delino-gateway rpc usage.get --json
```

Look for the Request ID, resolved model and attempts in the console. Mock requests appear in monitoring and incur no real usage or billing. Run `alias.set` again with `demo-v2` in place of `demo-v1`. The client can keep requesting `coding`.

## Connect an authorized provider

1. Use `catalog.search` and the provider's current documentation to check the API, model, region, retention and pricing. Register the approved endpoint with `provider.set`. For example, use `{"Name":"primary","BaseURL":"https://api.openai.com","RequiresKey":true,"Operations":["/v1/chat/completions","/v1/models"]}`.
2. Configure a [local secret reference](OPERATIONS.md#secret-references) and call `credential.set` with `{"Name":"service","Provider":"primary","Ref":"team-inference"}`. Only share upstream capacity with explicit authorization.
3. Check `model.list` with `{"Provider":"primary"}`. The gateway reads a compatible model index automatically and adds [prices and capabilities from models.dev](OPERATIONS.md#model-catalog-values) for curated providers. Use `model.sync` with `{"Provider":"primary","Key":"service"}` to read the index immediately. Confirm the current rates, context and features. Supply missing values with `model.set` or on the route. Keep unknown prices blocked.
4. Configure limits before changing `coding`. Replace the Mock route with a route that names `Provider`, `Key`, the upstream `Model` and verified capabilities. Use `simulate` with `Key` set to the virtual key ID and `Model` set to `coding`. Check the planned provider and fallback order. Run `estimate` with the same fields and `Text` for a preflight estimate.
5. A live SDK call or Playground comparison can incur charges. Check the Request ID and usage after the first call. Revoke the test credential with `key.revoke` using its `KeyID`. Sign out or use `session.revoke`, then clear the management environment variables.

To use several of your own subscriptions through one alias, follow [Pools of your own accounts](OPERATIONS.md#pools-of-your-own-accounts).

## Connect a coding agent

`delino-gateway setup` points Claude Code, Codex or OpenCode 2 at an alias. The following command uses your saved login or the current shell's management session to issue a virtual key for this client and computer. Use `codex` or `opencode` in place of `claude-code` for the other clients.

```sh
delino-gateway setup claude-code --model coding --issue-key --dry-run
delino-gateway setup claude-code --model coding --issue-key
```

The command edits only your user-level configuration and keeps the other settings and a backup. It stores the key in a separate private file. To restore the previous settings, run `delino-gateway setup claude-code --undo`. Check [what each client needs](OPERATIONS.md#coding-agents) and the [options](../../cmds/delino-gateway/README.md#connect-a-coding-agent), for example for Gateway Cloud.

## Let an AI agent operate the gateway

`delino-gateway mcp install claude-code` registers an MCP server that shows an AI agent your accounts, usage and problems. Add `--allow manage` to let it connect accounts and issue client keys with your approval. The agent never sees a provider key. See [the command reference](../../cmds/delino-gateway/README.md#let-an-ai-agent-operate-the-gateway).

## Contributing

See the [CLI guide](../../cmds/delino-gateway/README.md) and [Linux release instructions](packaging/README.md).

To work from a source checkout, use Go 1.26.1 or later, Node.js 24.8 or later and pnpm 10.34.10. Run the gateway and workspace tests before submitting changes.

```sh
pnpm install --frozen-lockfile
go test ./apps/gateway ./cmds/delino-gateway/... ./oss-servers/gateway/... ./protos/delino/gateway/...
pnpm exec turbo run build lint typecheck test --filter=@apps/gateway --filter=@delino-gateway/gateway --filter=@delino/gateway-protos
pnpm check:changed
```

For live console edits, run `PORTLESS=0 pnpm dev` with the [installation settings](OPERATIONS.md#installation-and-environment) and the default development address. Open <http://127.0.0.1:13801>. Rsbuild forwards management calls to the local Gateway on port 13800.

## Support and licensing

See the [operator guide](OPERATIONS.md) for migration, troubleshooting and recovery. To report a problem, [open a GitHub issue](https://github.com/delinoio/mono/issues/new). Include sanitized versions, Request IDs, expected and observed behavior, and a minimal reproduction with synthetic data. Exclude credentials, customer content, private configuration and full request dumps.

Delino Gateway uses the [Apache License 2.0](LICENSE). Retain the [project notice](NOTICE) and the applicable third-party licenses and notices when redistributing it.
