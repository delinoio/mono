# Repository Workflow Contract

## Scope

The base repository contains shared instructions, skills, documentation templates and formatting infrastructure. See [Delino Gateway](project-delino-gateway.md) for the Go workspace and embedded console.

## Installation

Use Node.js 24 from `.nvmrc` and pnpm 10.26.2 from `package.json`. Run `pnpm install --frozen-lockfile`. The prepare script installs Lefthook through `scripts/install-git-hooks.sh`. Archives without Git metadata skip hook installation. Linked worktrees may use their shared Git hooks directory; unrelated custom hook paths remain protected.

## Task orchestration

The pinned `turbo` dependency and root `turbo.json` orchestrate packages selected by `pnpm-workspace.yaml`: `apps/*`, `packages/*` and `servers/*`.

Root `pnpm build`, `pnpm dev`, `pnpm lint` and `pnpm typecheck` delegate to `turbo run`. Root `pnpm test` runs workspace tests and the repository-wide `test:tooling` task. The latter runs the existing formatter and hook fixtures directly and is registered as `//#test:tooling`. It is uncached so each invocation checks the current Git and hook environment. `prepare`, `format` and `format:check` remain direct commands: hook installation has side effects, and formatting depends on Git revisions, staged changes and untracked files rather than package inputs.

Root `pnpm dev` starts all workspace development servers together through the unfiltered `turbo run dev` command. Each workspace package that owns a development server exposes it through its `dev` script. Packages without a development server do not need a `dev` script. Package-specific development is available through an explicit filtered command; the root command always selects all packages.

Define each workspace task in its owning `package.json`. Declare workspace dependencies so Turbo can order tasks: builds depend on dependency builds, tests depend on dependency builds, and lint and typecheck tasks depend on their corresponding dependency tasks. Build output defaults to `dist/**`; packages with other outputs must override them in a package-local `turbo.json` that extends `//`. Declare any additional test reports or incremental compiler outputs there. Development tasks are persistent and uncached.

Turbo uses strict environment mode by default. Package contracts and package-local task configuration must declare environment variables, ignored configuration inputs and shared root inputs that affect results before enabling their caching. Keep side-effecting or environment-dependent tasks uncached when their inputs cannot be fully declared. Do not route Git-sensitive formatting through cached tasks or pass credentials through global environment wildcards. Remote caching is not configured. `.turbo/` is ignored local state; generated `dist` directories remain subject to the cleanup rule below.

For a package subset, use `pnpm exec turbo run <task> --filter=<package>`. Use `pnpm exec turbo run <task> --dry=json` to inspect the graph without running tasks. Root-only fixture execution is also available as `pnpm test:tooling`. New runtime projects must add their own contracts and package scripts before these commands can establish runtime acceptance.

## Formatting

Root `pnpm format` writes fixes and `pnpm format:check` checks without rewriting. Both use pinned Rstack and `rstack.config.ts`. Default local selection compares the merge base of `origin/main` and HEAD, including working changes and untracked files. Explicit `--base <sha> --head <sha>` arguments select that committed comparison. Local `--all` selects existing tracked files. Before the first commit, use `--staged`.

Lefthook runs `node scripts/ci/format-changed.mjs --staged --write` with `stage_fixed: true`. It preserves unstaged edits, supports initial commits and rejects parser failures. Select files with NUL-separated Git paths, skip deletions and symlinks, and preserve imported skills, generated files and lockfiles through shared exclusions.

CI requires an explicit comparison and rejects local `--staged` and `--all` modes. An unset, empty or case-insensitive `false` CI value means local execution; every other nonempty value enables CI restrictions.

## Validation

Run `pnpm test` for the embedded console and the formatter, hook and change-planning fixtures. CI plans affected fixtures and `pnpm format:check --base <sha> --head <sha>` on Ubuntu for pull requests, main pushes and manual dispatch. PR comparisons use the pull request base and head. Push comparisons use the prior and current commits. Manual comparisons use the merge base with `origin/main`; an optional `base` input selects another existing revision. A root push has no previous commit, so CI creates a local empty-tree comparison commit without pushing it. No full manual mode or macOS runners are configured.

The `changes` job resolves that comparison and runs `scripts/ci/plan.mjs` without installing dependencies. It publishes `base`, `head`, `format`, `fixtures`, `quality` and `runtime` outputs. The planner records the checkout revision, comparison and selections in logs and the job summary. Include deleted and renamed paths when selecting tests. Update the planner when shared validation dependencies change.

- The `quality` job runs if the formatter selects changed files or the planner selects fixtures. Pass the exact comparison to formatting. Rstack owns exclusions. Documentation-only changes select formatting without tests. Empty comparisons skip both validation jobs.
- Run the workspace and tooling tests with root `pnpm test` for changes to `servers/delino-gateway/package.json`, `servers/delino-gateway/turbo.json`, `scripts/install-git-hooks.sh`, `.nvmrc`, `package.json`, `pnpm-lock.yaml`, `pnpm-workspace.yaml`, `rstack.config.ts`, `turbo.json` or `lefthook.yml`.
- Run runtime checks for changes to Go files, `go.mod`, `go.sum` and non-Markdown files under `cmds/delino-gateway/`, `servers/delino-gateway/` or `packaging/delino-gateway/`.
- Run both test groups for changes to `.github/workflows/CI.yml`, `scripts/ci/` or non-Markdown files in `apps/delino-gateway/` and `protos/delino-gateway/`. The compiled binary embeds the console assets.

The `runtime` job and workspace test step use Go 1.26.x. The gateway package runs Go tasks from the module root. Disable Turbo caching for these tasks because they span the console, CLI, server, packaging and generated bindings and may use a local database. Only the test task receives the disposable test database URL. Check module integrity and tidiness with `go mod verify` and `go mod tidy -diff`. Check tracked Go files with `gofmt -l`. Run `go vet ./...` and `go test -race -count=1 ./...` from the repository root. Set `DELINO_GATEWAY_TEST_DATABASE_URL` only for tests and point it at an isolated disposable PostgreSQL database. CI uses PostgreSQL 17. Never supply a production database.

Regenerate bindings from the root with protoc 37.0, protoc-gen-go v1.36.12 and protoc-gen-connect-go v1.21.0. CI compares a clean generation with all committed Go and Connect bindings to detect missing, stale and obsolete files.

```sh
protoc --go_out=. --go_opt=paths=source_relative \
  --connect-go_out=. --connect-go_opt=paths=source_relative \
  "protos/delino-gateway/v1/"*.proto
```

Each CI run records the validation revision, comparison revisions, commands and results in its logs and job summary. Passing the fixtures and runtime tests does not establish live-account, accessibility, performance or release acceptance.

The `ci-result` job aggregates `changes`, `quality` and `runtime` through `needs`. It runs with `always()` so dependency failures do not skip the aggregate check. Failed or cancelled dependencies fail `ci-result`. The `changes` job must succeed. Each skipped validation job must have a false selection in the plan. Every new PR validation job must be included in `ci-result.needs`. The aggregate job runs on Ubuntu for the same PR, main-push and manual-dispatch events.

## Assets and licensing

Every repository-owned `dist` directory is ignored generated output and must be removed after validation. Assets at least 512 KiB require exact-path Git LFS attributes and hydration before use. There are no LFS assets in this base.

## Dependency updates

Renovate extends `github>delinoio/renovate-config`. Ordinary updates and lockfile maintenance use Monday 00:00–04:00 in `Asia/Seoul`; vulnerability updates retain the inherited immediate security policy. Follow the dependency security contract and retain unresolved findings in GitHub or CI records.
