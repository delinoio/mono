# Local Console Bug Bash

This contract owns `scripts/dev/qa/`, `scripts/dev/qa.test.mjs` and `apps/console/e2e/`. Run these commands from a trusted checkout on a local Linux or macOS development machine with Docker Compose, Go, OpenSSL, curl and the [workspace tools](repository-workflow-contract.md#installation). Use Docker with Linux containers matching the host architecture.

## Run

```sh
pnpm install --frozen-lockfile
pnpm --filter @apps/console exec e2e-web install chromium
codex login status
pnpm qa:bash
```

Use `codex login` to sign in with ChatGPT if needed. Exploration consumes that account's Codex usage. The launcher checks the login, clears API key overrides for the adapter and refuses CI. No Infisical login or cloud service credentials are needed. Browser observations go to Codex. Use synthetic data only.

Bug Bash defaults to `gpt-6-luna` with `high` reasoning effort, independent of local Codex defaults. Use `--model <model-id>` and `--reasoning-effort <effort>` together or separately to override those defaults for one run. For example, `pnpm qa:bash --product console --reasoning-effort xhigh` keeps Luna and changes only the effort. All selected areas use the same settings. Choose a combination supported by your Codex account. If the ACP session cannot confirm both settings, exploration fails rather than falling back to a different model or effort.

- `pnpm qa:bash` starts a fresh environment if one is not running, checks it, explores it and removes the environment it created. A stack already running in this checkout is reused and kept, including any changes from the exploration.
- `pnpm qa:bash --product sandflow` selects one area. The choices are `console`, `accounts`, `ownsand`, `sandrun`, `sandcrew`, `sandflow` and `gateway`.
- `pnpm qa:bash --concurrency 7` runs up to seven scenarios at once (the default). Set a positive integer to change the limit. Use `--concurrency 1` to run in sequence. The runner starts no more workers than there are scenarios. Lower the limit to reduce peak browser memory use and concurrent Codex requests.
- `pnpm qa:up` creates a stack, builds the current checkout and runs deterministic browser checks without invoking Codex. `pnpm qa:status` lists its containers and checks the HTTPS endpoints.
- `pnpm qa:reset` discards the active stack and its data, rebuilds and seeds again. Use this after source changes or to repeat the initial state.
- `pnpm qa:down` removes this checkout's active Compose project, volumes, credentials and browser profiles. Reports survive teardown. Use it after a forced stop.

## Environment and fixtures

The launcher generates a private Compose file with pinned images and a unique project name. It cross-compiles Linux binaries for the six APIs and builds the two web apps from their Rsbuild configs using explicit public settings. Caddy serves the apps and proxies Logto and the APIs through one dynamic IPv4 loopback port. The isolated browser resolves QA hosts and trusts the generated certificate by its public key for this run. It redirects suite navigation to local origins, blocks other requests and disables service workers. The host's DNS and certificate store stay unchanged.

Postgres, Logto and the APIs use an internal Docker network. Logto and each API have separate databases. The local Logto tenant has two SPA registrations, six API resources, synthetic users, and service clients with scoped grants. The five product APIs use the Accounts directory. The deterministic `e2e` suite signs in as Alice, creates Acme Robotics, switches to the personal organization and back, invites Bob, accepts in a clean browser context, grants Bob OwnSand membership and checks his product menu. It verifies a successful RPC in each product under Acme and follows the billing link to Accounts. No product resource is required to make the catalog visible.

The seed creates a Linux dev session profile named `qa-linux-dev` in SandRun with no maximum lifetime. It enables that profile in SandCrew organization settings and verifies it appears in both the new session form and the SandFlow workflow editor. This exercises delegated access across APIs without starting a job. It also creates a Gateway team and checks that the default workspace opens the provider setup page.

The stack tests the control plane. GitHub, email, payment, object storage and model providers are offline. The APIs use fixture settings where required. There are no attached runtimes, VM workers, workflow workers or external execution jobs. Treat results that require those dependencies as unverified.

## Results

Each area has two scenarios: `journey` checks a primary task and `navigation` checks a different path without saving changes. A full run starts 14 explorations and can use more Codex quota than a single pass. The runner queues all selected areas for `journey` first. Each free worker takes the next scenario without waiting for other workers to finish. With `--product`, both scenarios for that area can run at once.

Each scenario has its own browser profile, Codex agent, five exploration steps and a five-minute budget. The shared sign-in setup supplies the generated password through an `e2e` secret and restores Alice's session before exploration. All scenarios share the seeded tenant. Changes that one scenario saves can appear in another.

Output lives under `apps/console/.e2e/qa/`, or `.t3-tmp/qa/` in a T3 worktree. Keep `active/` private. Each `reports/<timestamp>/` contains:

- `findings.jsonl`: the runner prints each new finding and appends it to this file as it arrives. Use `tail -f` to watch the file during exploration.
- `<area>/<scenario>/report.json`: the original scenario report with steps and available evidence.
- `summary.md` and `summary.json`: final results in queue order. The runner retains live findings even if a scenario fails to write its report. It also adds findings that appear only in the completed reports.

Both live and final results group findings by area, kind, path, title and observed result. The comparison ignores case and repeated or surrounding whitespace in the title and observed result. The live stream shows the first arrival. The final summary lists each group under the first matching scenario in queue order, with the highest severity and links to available screenshots. Grouping does not change scenario status. Check the actual steps, reproduce observations and compare them with the product contract before filing. Reports are local and may include test data.

Exit status 0 means all selected explorations finished without an issue. Warnings remain in the report. Status 1 signals an issue or a launcher failure. Status 2 indicates missing or incomplete exploration results, including exhausted budgets. Findings are retained even if the exploration was incomplete.
