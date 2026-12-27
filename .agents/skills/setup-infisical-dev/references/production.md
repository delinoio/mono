# Production server variables

Use this procedure only for an explicit production invocation. Follow the [shared safety rules](../SKILL.md#safety-rules), [Server production configuration](../../../../docs/repository-environment-contract.md#server-production-configuration) and [deployment workflow](../../../../docs/repository-workflow-contract.md#server-configuration). Do not run the development inventory, personal override or startup steps.

## Confirm access and scope

1. Confirm the user is an authorized production operator using their own existing access. Developers have no `prod` access. Never grant access, request a token, use the deployment job's read-only OIDC identity or fall back to `dev`. Stop on insufficient permissions.
2. Ask which servers to configure if unspecified. Match each to a `servers/<server>/package.json` with a `deploy.target` of `fly` or `vps`. Use exactly `/servers/<server>`; exclude apps, the self-hosted Gateway, shared libraries, subfolders and CI credentials. Respect any narrower list of variable names.
3. Run [step 1](../SKILL.md#1-check-the-prerequisites) with Bash (Git Bash on Windows), the current CLI and `prod`. Have the operator identify the trusted HTTPS origin used by `deploy-servers` before connecting. Pin it with `--domain="<verified-origin>"` on every network command. Use the selector-clearing prefix and logging controls shown below, including on writes. Suppress raw CLI diagnostics and write output; report failures by operation, folder and name only.
4. Before reading secrets, show the origin, organization and project display names, `prod` and server folders. Require the operator to confirm that this checkout points to the **deployment** project and instance, not just a project with a `prod` environment. Do not request GitHub environment secrets or IDs. Stop if the host, linked project, organization or authorization cannot be verified, including an `unknown` organization.

## Inventory direct shared names

Read the server's production contract via the [catalog](../../../../docs/README.md), its runtime configuration validation and its deployment settings. Use `.env.example` for names and formats only. Do not use the development launcher, local defaults, sandbox credentials or example placeholders as production sources.

For each confirmed folder, substitute the verified origin and server directory name below. Check the flags with `infisical export --help` first. This single pass excludes imports and personal overrides and avoids expanding references during inventory. Never run the export alone. Bash `pipefail` prevents a failed export that emitted valid JSON from looking successful.

```sh
set -o pipefail || exit 1
folder='/servers/<server>'
[[ $folder =~ ^/servers/[a-z0-9][a-z0-9_-]*$ ]] || exit 1
names=$(env -u INFISICAL_TOKEN -u INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN -u TOKEN -u INFISICAL_PROJECT_ID \
  -u LOG_LEVEL -u LOG_DESTINATION -u LOG_FORMAT \
  infisical export --domain="<verified-origin>" --env=prod --path="$folder" --format=json --silent \
  --include-imports=false --secret-overriding=false --expand=false \
  --log-level=warn --log-destination=stderr 2>/dev/null \
  | node -e '
    const input = require("node:fs").readFileSync(0, "utf8");
    try {
      const exported = JSON.parse(input);
      if (!exported || typeof exported !== "object") process.exit(1);
      const names = Array.isArray(exported)
        ? exported.map((entry) => entry.key)
        : Object.keys(exported);
      if (names.some((name) => typeof name !== "string" || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))) process.exit(1);
      console.log(names.sort().join("\n"));
    } catch {
      process.exit(1);
    }
  ') || exit 1
printf '%s\n' "$names"
```

On failure, do not assume an empty folder. Check the exact folder with `infisical secrets-manager folders get <server> --env=prod --path=/servers` using the same prefix and origin. Plan creation only for a confirmed missing folder. Stop on any other failure or unclear result. An empty folder cannot deploy.

## Plan and write

- Preserve existing names by default. Flag unexpected or forbidden entries for operator review; never prune, delete or rotate them as part of setup. Fly replaces its app secrets at deployment, so an omitted name can remove a live secret.
- Classify missing names as `unset` (documented production default or deployment-owned), `derived` (cite the production source), `generated` (only a new key explicitly permitted by the contract and approved by the operator), `user` or `optional`. Ask in one batch about required inputs and optional features, explaining purpose, source, format and impact. Keep skipped items unresolved. Use production-specific tenants and credentials, including [billing credentials](../../../../docs/repository-environment-contract.md#billing-integration-credentials).
- Require names matching `[A-Za-z_][A-Za-z0-9_]*`. Never set `ADDR` or `FLY_*`. Validate each new value privately against the server schema: no CR, LF or NUL; use only documented single-line encodings. Deployment expands `${...}` references; do not introduce cross-environment references. Never use imports or personal overrides to satisfy a requirement.
- Show a names-only plan with the verified target, folders, `shared` scope, sources, proposed folder creations, creates, updates, preserved names and unresolved requirements. Require explicit approval of the **production** plan and each specific replacement. Target confirmation alone does not authorize writes.
- Before each write batch, recheck the checkout's linked project ID privately, host, organization, environment and scope against the approved target. If anything changes, stop, verify again and obtain fresh approval. Never switch targets or retry a failed create as an update.
- Use the same prefix, origin and logging controls as the inventory. Create approved missing folders first with `infisical secrets-manager folders create <server> --env=prod --path=/servers`. For each approved name, use `infisical secrets-manager secrets create --env=prod --path="/servers/<server>" --type=shared NAME=@<file>` or `update` for a specifically approved replacement. Use the harness's private file input (`request_secret` with `delivery: "file"` in T3 Code) or a private `0600` file for each value, never chat or literal arguments. Delete each file immediately even on failure or cancellation. Record per-name outcomes; stop on failure and report partial progress.

## Verify without deploying

Repeat the same direct shared inventory. Report the target, per-folder name coverage, write outcomes, skipped names, blockers and remaining operator actions without IDs or values. Name presence does not verify an update's value, reference expansion, runtime readiness or deployment. Do not start local processes with production values, run `pnpm dev`, invoke deployment scripts, edit live Fly or VPS settings or trigger a release.

Explain that the next deployment of each affected server applies the change. For a configuration-only deployment, point to a `none` changeset for that server. Do not create one unless separately requested.
