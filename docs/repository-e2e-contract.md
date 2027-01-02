# Repository End-to-End Testing Contract

## Scope

This contract owns browser end-to-end (e2e) tests for web apps under `apps/`, including Console fixtures and real API tests under `apps/console/products/`, and the MCP server that coding agents use to write and debug them. It applies to `console`, `accounts`, `delino-site`, `delino-docs`, `ownsand-console`, `sandrun-console` and `sandcrew-console`. Unit tests, API server tests and native platform tests are out of scope.

## Framework

- Use the [`e2e`](https://www.npmjs.com/package/e2e) npm package (SDK, runner and CLI) with the `@e2e-dev/web` engine. The engine drives Chromium through a pinned `playwright-core`; do not add `playwright` or `@playwright/test`.
- Use the `ai` package (Vercel AI SDK) for the model behind `agent.*` steps in the app suites. [Local Console exploration](#local-console-exploration) uses the Codex ACP executor.
- Pin `e2e`, `@e2e-dev/web` and `ai` to exact versions in each app's `devDependencies`. Keep every app on the same versions. The root `package.json` also pins `e2e`, at the same version, for the [MCP server](#mcp-server). `e2e` is pre-1.0, so review its changelog for config and API changes before an upgrade.
- The runtime is Node.js from root `.nvmrc`. `e2e` requires Node.js 24.8 or newer.

## Layout

Each app that has e2e tests owns these paths:

| Path                       | Purpose                                                         |
| -------------------------- | --------------------------------------------------------------- |
| `apps/<app>/e2e.config.ts` | Runner config: target, app command, test glob and agents.       |
| `apps/<app>/e2e/`          | Test files named `*.e2e.ts`.                                    |
| `apps/<app>/.e2e/`         | Ignored run output: report, results, logs and the replay cache. |

An app with a [real API suite](#real-api-suites) also owns `apps/<app>/e2e-api.config.ts` and `apps/<app>/e2e-api/`.

- `projectId` is the app's package name, `@apps/<app>`. The Console UI has one project, `@apps/console`. Product cases live in `apps/console/e2e/<product>/`. Use the production shell and `/orgs/{slug}/{product}` routes for product flows. The same test server can mount a component fixture for states the shared directory cannot expose, such as product sign-in or an invitation before membership. Product packages retain fixture helpers and real API tests.
- The config and the tests are part of the app's TypeScript project. Include `e2e` and `e2e.config.ts` in the app `tsconfig.json`, so `typecheck` covers them.
- Root `pnpm test:e2e` runs the default suite of each app through Turbo. The four consoles use the real API runner. Docs and Site run `e2e run` without a backend. `pnpm test:e2e:mock` runs Accounts and the integrated Console with fake responses. `pnpm test:e2e:ui` runs `test:e2e:mock` and the two `test:e2e:site` tasks without Postgres.

## App under test

- The runner starts the development server through `app.command` without a shell and stops it when the run ends. Use `process.execPath` as the executable and the absolute path to the installed JavaScript CLI as the first argument. This lets Node start the CLI on Windows without a command shim. The Rsbuild apps resolve `bin.rsbuild` from each app's installed `@rsbuild/core` package manifest. `delino-docs` and `delino-site` resolve `bin.rspress` from each app's installed `@rspress/core` package manifest through `scripts/dev/rspress-e2e/rspress-bin.ts`. That directory holds the e2e support modules that both apps share: the Rspress CLI lookup, the offline Cloudflare Pages routing, the check that build artifacts list no 404 page, the color contrast and appearance helpers of the theme tests, the Markdown bundle helpers of the production Markdown checks and the fixed-port development server suite factory. A change there runs both suites.
- The target URL is `http://127.0.0.1:0`. The runner selects a free loopback port and passes it as `{port}` to `--port`, with `--host 127.0.0.1`. This is an exception to the fixed development ports in the [environment contract](repository-environment-contract.md#process-boundaries). Default Portless development also uses a free loopback backend port, which Portless assigns independently of the browser runner. The full Docs and Site suites also need the fixed port for the no-flag test below.
- The app command receives only `PATH`, `HOME` and temporary-directory variables from the host. Build-time variables such as `PUBLIC_API_ORIGIN` use their defaults unless the config passes them explicitly. A config whose app reads `.env` files (an app with a `.env.example`) passes `--no-env` to `rsbuild dev`, so local dotenv files do not change the suite; `accounts` and `console` do. Without the dotenv step the Rsbuild CLI does not expose `process.env` values to `import.meta.env`, so such an app inlines the `PUBLIC_*` values that the suite needs through `source.define` in its `rsbuild.config.ts`. `apps/accounts/src/e2e-config.test.ts` checks the executable, CLI path and server arguments of each Rsbuild app. It also checks that every app with a `.env.example` and an e2e config passes `--no-env`. The Accounts `turbo.json` lists these config and example files as `test` inputs, so changes in a sibling app invalidate the cached test result.
- An app whose pages need a signed-in user and an API server may run its suite against an in-browser fake API that its own contract defines, selected by a build-time variable that the config passes and that production builds reject. The Console test config substitutes Logto and Connect clients for the shell. It sets `PUBLIC_OWNSAND_MOCK_API`, `PUBLIC_SANDRUN_MOCK_API` and `PUBLIC_SANDCREW_MOCK_API` to `true` for the [OwnSand](apps-ownsand-console-foundation.md#build-and-test), [SandRun](apps-sandrun-console-foundation.md#build-and-test) and [SandCrew](apps-sandcrew-console-foundation.md#build-and-test) module fixtures.
- Server output goes to `.e2e/logs/app.log`.
- `delino-docs` and `delino-site` also test the fixed-port rule of their development servers in `e2e/dev-server-port.e2e.ts`, which pass their fixed port and app directory to `defineDevServerPortSuite` in `scripts/dev/rspress-e2e/dev-server-port.ts`. These tests run no browser step. Each test holds a loopback port with a `node:net` listener, starts `rspress dev` as a child process with an argument array and `shell: false`, through the same Rspress CLI file and the current Node executable (`process.execPath`) as the app command, with only the host variables that the app command receives (`PATH`, `HOME` and temporary-directory variables) so that `PORTLESS_URL` and `PORT` in the parent environment cannot change the port, and expects a non-zero exit with the port-conflict message `Port <n> is occupied` instead of a start on another port. Under `strictPort`, Rsbuild 2.3.10, the version that `@rspress/core` 2.1.6 uses here, reports this message on the first `EADDRINUSE` and does not try the next port, so the message is the same whether the next port is free or busy.
  - The no-flag test must bind the app's fixed loopback address from `rspress.config.ts` before starting the child. Docs uses `127.0.0.1:13500` and Site uses `127.0.0.1:13600`. Free the matching port before running the full suite. If a direct `dev:app` launch, a Portless bypass, default preview, or another listener still holds the port after the one-second `EADDRINUSE` retry window, the fixture reports `Could not bind the test listener to 127.0.0.1:<port> within 1000 ms` before it starts Rspress. Other bind errors fail immediately.
  - The explicit-port test binds an ephemeral loopback port and passes that port on the command line, as the runner does.
  - Both tests hold their listener until the child closes, including when the test kills the child on timeout.
- Browser tests use the development server. The `delino-docs` and `delino-site` suites also inspect HTML and Markdown from an isolated production build. Cloudflare Pages `_headers`, the Cloudflare Pages single-page-application fallback (served only when the output has no top-level `404.html`), and deployed origins are outside the suites’ scope.

## Tests

- One top-level `describe` per feature and one behavior per test, in arrange, act and assert order.
- Prefer deterministic locator steps (`screen`, `browser`, `expect`) for exact values and navigation.
- Tag every test that calls `agent` with `agent` (`{ tags: ["agent"] }`). Such tests need model access; runs without a model key exclude them with `--exclude-tag agent`.
- End every `agent.act` with a locator or engine assertion, so the replay cache can record it.
- Pass `vision: "only"` to an agent judgment (`agent.assert`, `agent.waitFor` or `agent.extract`) about how the page looks, such as prominence, color or layout. The default judge sees only the semantic tree, which has no styles, and returns an inconclusive result for such a judgment.
- Do not put secrets in test code. Declare them under `credentials` or `secrets` in the config.

## Real API suites

A suite against a fake API cannot find a difference between the fake and the server. Accounts, OwnSand, SandRun and SandCrew run their default suites against their own API server and a real Postgres database.

After `pnpm install`, build the workspace dependencies and install Chromium. Set `E2E_TEST_DATABASE_URL` to a Postgres URL whose user can create databases. Run these commands from the repository root:

```sh
pnpm exec turbo run build --filter='@apps/accounts^...' --filter='@apps/console^...'
pnpm --filter @apps/console exec e2e-web install chromium
pnpm test:e2e:api
```

With no app name, the runner starts all four suites in parallel on the same machine. Each suite owns its ports, processes and database. The runner waits for all suites to finish cleanup and reports all failures together.

On POSIX systems, `SIGHUP`, `SIGINT` and `SIGTERM` stop the suites. The runner keeps cleaning up after repeated signals and exits with a failure status after cleanup.

Append `console` to run the three product suites together. Append `accounts`, `ownsand`, `sandrun` or `sandcrew` to run one suite. Arguments after the app name go to `e2e run`. Set `E2E_API_LOGS=1` to print service logs.

- Put `e2e-api.config.ts` and `e2e-api/` in `apps/accounts/` for Accounts or `apps/console/products/<product>/` for a Console module. The output goes to `.e2e/api/`. The `e2e` MCP sessions of the app config and the `flaky-test` job do not run these tests.
- The TypeScript runner in `scripts/dev/e2e-api/` builds the required Go programs, starts the database and external service fixtures, starts the API and waits for it to become healthy. It runs `e2e run` with the app config and stops the processes on exit. The database fixture creates a unique database per suite and drops it when the runner closes its input. After an ambiguous result of the create, for example a lost connection, it waits until the server ended the creator session, drops the database and fails, as the [`dbfixture` rules](repository-workflow-contract.md) describe. A definite create error drops nothing. When the admin password comes from a passfile, the fixture writes the passfile of the child URL into a private directory in `TMPDIR` and removes that directory before it exits, after success or failure. A process that a signal kills cannot drop the database or remove the passfile. Go tests do not start browser tests.
- The suites import modules of the runner, so the `typecheck` and `lint` tasks of each console read them. The console `turbo.json` declares `scripts/dev/e2e-api/*` as an input of these tasks, and a change there selects the `workspace` output. Without them, CI does not check the console types again, or Turbo restores a cached pass.
- The runner reserves distinct loopback ports for the console and API of each suite. All suites start their fixtures and reserve their ports before releasing any reservation to a console or API child process. If setup fails, it reports the failure after cleanup and lets the remaining suites proceed. The API uses the console's origin as its allowed CORS origin. The config fails without the variables of the runner.
- Fakes replace only services outside the API server under test, for example Logto, Delino Accounts and object storage. The suite needs no secret, so it can also run for pull requests from forks.
- The harness signs access tokens with a test key that the server trusts. The tests store them as a Logto SDK session. The suite does not cover the sign-in redirect.
- Tests in one suite share a database. Each test creates its own user. For product APIs, provision organizations, memberships and grants through the Accounts fixture. Exercise team creation and invitations in the integrated Console QA suite. Supply any billing account through the usage fixture. Only a test that needs an enrolled device uses the [OwnSand runner's organization](project-ownsand.md#end-to-end-test). OwnSand uses an Accounts fixture. SandCrew uses a SandRun fixture.
- Use the real API for normal flows, including empty lists, permissions, pagination and changes that must persist after a reload. Use a fake only when a test needs specific conditions that the server cannot reliably produce, such as a delayed or malformed reply, or when the test isolates presentation or the mock build. State the reason in the test name or fixture. Keep each assertion in the suite that can verify it.

## MCP server

Coding agents use [`e2e mcp`](https://e2e.com/docs/reference/mcp) to open a live session on an app, try locators and run one test while they write or debug tests.

- `.mcp.json` (Claude Code) and `.codex/config.toml` (Codex) register the server as `e2e`. Both run `pnpm exec e2e mcp` in the directory where the client starts, so start the client at the repository root after `pnpm install`. Claude Code asks for approval before it first starts a project server, and Codex reads the file only in a trusted project.
- The root has no e2e config. Pass an app's config to `open_session`, for example `{config: "apps/console/e2e.config.ts"}`. Without it the call fails with `CONFIG_NOT_FOUND`.
- The app directory is the project root of a session, so `test` and screenshot `path` values are relative to it, for example `{config: "apps/accounts/e2e.config.ts", test: "e2e/home.e2e.ts:35"}`.
- A screenshot with a `path` is written into the app directory, and a hidden directory is refused. Omit `path` to only receive the image, or delete the file afterwards. Recordings go to `apps/<app>/.e2e/videos/`.
- A session starts the app with the config's `app.command`, not with the `dev` script, so it has the same fixtures and fake APIs as the tests. It does not verify a real backend.
- The server needs no model key. A test that a session runs needs one for an agent step that the replay cache cannot serve. The server reads the environment of the MCP client, not of the agent's shell.
- The `run_code` tool runs unconfined JavaScript in the server process, cannot be turned off and is reached through the `call` tool. Do not add `call` to a committed auto-approval list.

## Model

- Agents use Vercel AI Gateway through `gateway()` from `ai`. The default agent model is `openai/gpt-6-luna-fast`.
- `gateway()` reads `AI_GATEWAY_API_KEY`, or a Vercel OIDC token (`VERCEL_OIDC_TOKEN`) when the key is not set. Locally, export the key in the shell that runs the suite. Never commit it.
- Tests without agent steps make no model calls and need no key.

## Local Console exploration

The [local Console Bug Bash](repository-qa-contract.md) runs the integrated shell, Accounts and all five product APIs. It is an opt-in exception to the per-app dev server and suite layout. The Compose launcher owns startup and teardown. Its local runner selects `apps/console/e2e/bug-bash.ts` explicitly so CI does not collect it with the standard `*.e2e.ts` suites. Only `apps/console/e2e/browser.ts` imports the web engine's exact `playwright-core` version to launch and close Chromium with the stack's DNS, proxy and certificate settings. The `@e2e-dev/web` engine connects over CDP and owns browser contexts, navigation, interactions and checks. Both `run` and `explore` from `e2e/runner` use the same `test.setup` to sign in and save a session for that run. Only exploration uses the Codex ACP executor. No Turbo test task or CI job invokes the Bug Bash.

## Replay cache

The replay cache is local state under `.e2e/cache/` and is not committed. Local runs record verified `agent.act` steps and replay them without model calls. CI starts with an empty cache in read-only mode, so agent steps in CI call the model on every run. Committing the cache requires a change to this contract and review of the recorded entries.

## Commands

Run from the repository root after `pnpm install --frozen-lockfile`:

- Run Console UI tests with `pnpm test:e2e:mock --filter=@apps/console`. Run the default suites of one app with `pnpm test:e2e --filter=@apps/<app>`. Use `pnpm test:e2e:api <product>` for one Console module after building the dependencies. Missing browsers download on first run.
- `pnpm test:e2e`: run the real API suites and static sites. Set `E2E_TEST_DATABASE_URL` as described in [Real API suites](#real-api-suites). Turbo builds the workspace dependencies first.
- `pnpm test:e2e -- --exclude-tag agent`: run without agent-tagged tests, for example without a model key.
- `pnpm --filter @apps/<app> exec e2e-web install chromium`: install Chromium once before parallel runs, so several suites do not download it at the same time.

All browser tasks are uncached. They pass `CI`, `E2E_TELEMETRY_DISABLED` and `PLAYWRIGHT_BROWSERS_PATH` through Turbo strict environment mode. Mock and site tasks also pass `AI_GATEWAY_API_KEY` and `VERCEL_OIDC_TOKEN`. The real API tasks pass `E2E_*`, `PG*` and the app-specific `*_TEST_DATABASE_URL`. OwnSand also passes `OWNSAND_VZ_TEST_KERNEL` and `OWNSAND_VZ_TEST_ROOTFS`.

## CI

- On pull requests, the separate `flaky-test` job runs each app's added or modified `*.e2e.ts` files 20 times with browser retries (`--retries 0`) and the replay cache (`--no-cache`) disabled. Ten runners run two rounds each in parallel. A failure cancels the remaining batches. As in the full suite, a missing model key excludes tests tagged `agent`. A selected file containing only these tests may then have no runnable cases.
- The CI planner selects the `e2e` job when a path inside an `apps/<app>/` package changes (with the exception below for `apps/delidev/` and `apps/lino/`) or when a path starts with any of these workspace package prefixes: `apps/gateway/`, `packages/byoa-react/`, `packages/delino-auth/`, `packages/delino-i18n/`, `packages/delino-ui/`, `packages/sandrun-sdk/`, `protos/delino/accounts/`, `protos/delino/byoa/`, `protos/delino/gateway/`, `protos/delino/ownsand/`, `protos/delino/sandcrew/`, `protos/delino/sandflow/`, `protos/delino/sandrun/`. The app suites render sources from these packages, which are the workspace dependencies, direct and transitive, of the apps except `apps/delidev/` and `apps/lino/`. In `apps/delidev/` and `apps/lino/`, only `package.json`, `turbo.json` and `turbo.jsonc` directly inside the app select `e2e`: these native apps have no browser suite and no workspace dependent, but every browser job installs the workspace and loads its task graph. A planner test fails when one of them gains a `test:e2e*` script or a dependent, and it must then leave the exclusion. The native-only workspace packages `packages/byoa-tauri/` and `protos/delino/lino/` are dependencies only of `apps/delidev/` and `apps/lino/`; their sources do not select `e2e`, and like the native apps only `package.json`, `turbo.json` and `turbo.jsonc` directly inside them select `e2e`. A planner test fails when an app except those two depends on one of them, which must then leave the exclusion, or when another workspace package becomes native-only, which must then join the exclusion. A change under either SandRun path selects `e2e` even if no app directory changes. A planner test keeps the package list in sync with the workspace dependencies of the apps except `apps/delidev/` and `apps/lino/`. The planner also selects `e2e` when `.github/workflows/ci-e2e.yml`, `.nvmrc`, `package.json`, `pnpm-lock.yaml`, `pnpm-workspace.yaml` or the root `turbo.json` or `turbo.jsonc` changes. A `turbo.json` or `turbo.jsonc` directly inside any workspace package also selects the browser matrix. The `other` group loads task configuration even for packages without browser tasks. An edit, deletion or rename of a `.patch` file under `patches/` also selects `e2e`, and so does a change to `assets/delino-logo*.png`, which the Rspress sites build with and their suites compare. A change to the root or `assets/` Git attributes also selects the browser suites because it can change whether checkout materializes the LFS logo. The planner selects `e2e` for every push to `refs/heads/main`, regardless of the comparison, so a cancelled main-push run cannot leave its e2e validation unrun. The job runs the mock and static site suites on Ubuntu.
- The `e2e` matrix runs ten jobs in parallel with `fail-fast: false`. Each runner installs Chromium with system dependencies and runs `pnpm test:e2e:ui <filters> -- --reporter list,junit`. Seven jobs select `--filter=./apps/console` with `--shard 1/7` through `--shard 7/7`. The runner distributes the full Console suite by test count and keeps serial groups together. Accounts and Docs each have one job. The `other` group uses `--filter=!./apps/console --filter=!./apps/accounts --filter=!./apps/delino-docs` for Site and any new suites.
- The separate `e2e-api` job runs `pnpm test:e2e:api` on Ubuntu with a Postgres service container. The planner output `e2eApi` selects it for changes to the four consoles, their workspace dependencies, the shared runner, their API servers, the OwnSand agent and guest, shared Go packages and protocols they use, `go.mod`, `go.sum`, or a shared input that also selects `e2e`. Every push to `refs/heads/main` also selects it. A server-only change selects this job without selecting the `e2e` matrix. The job needs no secret and uploads results as `e2e-results-api-<attempt>`.
- The model key comes from the `AI_GATEWAY_API_KEY` repository secret. Pull requests from forks do not receive secrets; when the key is empty, the job excludes tests tagged `agent` and records that in the job summary.
- Each UI job uploads its `apps/*/.e2e/` reports, results and logs as a separate `e2e-results-<group>-<attempt>` artifact for seven days. `<attempt>` is `github.run_attempt`: **Re-run failed jobs** keeps the run ID and `actions/upload-artifact` rejects an existing name, so each attempt publishes under its own name. The first attempt's diagnostics stay available next to the reports of a passing retry. The group names are `console-1` through `console-7`, `accounts`, `delino-docs` and `other`. The upload sets `include-hidden-files: true`, because `.e2e/` is a hidden directory. The replay cache is not uploaded.
- Each UI job's validation summary states its scope: headless Chromium against development servers, plus, for the `delino-docs` and `other` groups, isolated production Rspress builds of Delino Docs and Delino Site that check Markdown discovery. The summary keeps the job result and does not claim a Cloudflare Pages deployment, an account check or release acceptance.
- The job sets `E2E_TELEMETRY_DISABLED=1`.
- The job reads the Vercel Remote Cache for the cached dependency builds that the mock suites depend on, and writes it only on `refs/heads/main`. The suites themselves stay uncached. See [CI caching](repository-workflow-contract.md#validation).
- See the [workflow contract](repository-workflow-contract.md#validation) for the planner and the aggregate `ci-result` check.
- The [nightly workflow](repository-workflow-contract.md#nightly-tests) runs the mock and site suites ten times on `main` with browser retries (`--retries 0`) and the replay cache (`--no-cache`) disabled. It lists results by round. Each round can incur model charges when `AI_GATEWAY_API_KEY` is available. Without the key it excludes tests tagged `agent`.

## Security

- The model key reaches the tests, the config and every dependency in the job. Give it only to trusted branches; GitHub withholds secrets from fork pull requests.
- Set a spending limit on the AI Gateway key.
- Replay cache entries store typed values. Review them before any decision to share or commit them.

## Change Triggers

- Update this contract, the affected app contracts and the [workflow contract](repository-workflow-contract.md) when the framework, the layout, the MCP server registration, the model provider, the cache policy or the CI job changes.
- Add an app to this contract when it gains an e2e suite.

## References

- [e2e documentation](https://e2e.com/docs)
- [repository-workflow-contract.md](repository-workflow-contract.md)
- [repository-environment-contract.md](repository-environment-contract.md)
- [apps-accounts-foundation.md](apps-accounts-foundation.md)
- [apps-delino-site-foundation.md](apps-delino-site-foundation.md)
- [apps-delino-docs-foundation.md](apps-delino-docs-foundation.md)
- [apps-ownsand-console-foundation.md](apps-ownsand-console-foundation.md)
- [apps-sandrun-console-foundation.md](apps-sandrun-console-foundation.md)
- [apps-sandcrew-console-foundation.md](apps-sandcrew-console-foundation.md)
