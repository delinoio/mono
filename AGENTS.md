# Repository instructions

## Task scope

- When asked to identify, organize or register work, do not perform that work unless the user explicitly requests it.
- Run `pnpm check:changed` for implementation changes. For documentation-only changes, run only documentation checks.
- Fix failures caused by your changes. Report unrelated failures without changing unrelated code. Never expand the task just to make CI pass.

## Threads

- Do not search for, list or read other agent threads, including their messages, session transcripts, unmerged branches and worktrees, even when they look related to the task. Work from the user's messages in the current thread and the repository. Read another thread only when the user explicitly asks for it in the current thread. Tasks that the current thread delegated are part of it.

## Contracts

- `docs/` is the source of truth. Use [the documentation catalog](docs/README.md) to find the project index and domain contracts that own the paths you change, and read them before you change behavior. New technology choices follow [the repository defaults](docs/repository-defaults.md).
- When behavior changes, update the owning contract in the same change. A new project needs `docs/project-<id>.md` and one domain contract before runtime code.
- When you edit documentation, do not drop, merge or reinterpret source-backed content on your own; ask when scope or intent is unclear. Public documentation describes user-facing behavior, not repository internals.
- Change an `AGENTS.md` file only when a development procedure, directory ownership or development rule changes, and only for what a check cannot decide. Add a checkable rule to `scripts/ci/repository-rules.mjs` instead. Keep feature requirements in contracts.
- For Delino-hosted services, Logto is the only identity provider and Delino Accounts owns account management and billing. The [self-hosted Gateway](docs/project-delino-gateway.md) manages installation identities and budgets locally. Follow [authentication](docs/repository-auth-contract.md) and [billing](docs/repository-billing-contract.md).
- Delino service configuration and secrets come from Infisical, while self-hosted Gateway operators supply their own settings. For Delino services, follow [the environment contract](docs/repository-environment-contract.md).

## Local development

- Always use the repository's `dev` scripts to start apps and services locally. Run `pnpm dev` for the workspace or the documented development task for a single app or service. For Gateway alone, run `pnpm exec turbo run dev:gateway`.
- `e2e mcp` sessions are an exception: they start an app from its e2e config. See the [MCP server rules](docs/repository-e2e-contract.md#mcp-server).
- Let the script select the development URL and port. Do not bypass it by running a binary directly or copying a port from installation instructions.

## Code

- Investigate the cause of a failing check. Never weaken assertions, skip tests, suppress diagnostics, reduce coverage or relax CI requirements just to make checks pass. When a check is wrong, explain why and preserve coverage of the intended behavior. For bug fixes, verify a regression test fails before the fix and passes afterward when feasible.
- Prefer enum types over strings.
- Explain each workaround in a comment: why it exists, its scope and the condition for removing it.
- Log enough structured events to debug failures (`log/slog` in Go, `tracing` in Rust). Never log secrets.
- Do not guess about external tools, services or APIs; search the web.

## Commits and pull requests

- Commit each coherent unit of work after its checks pass. Never use `--no-verify`. If a Git hook binary is missing, run `pnpm install`.
- End a commit message with one `Co-Authored-By:` trailer for each AI model that wrote content, with the exact model name and version and the provider's no-reply address, for example `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- A change that must be deployed or released adds `.changeset/<kebab-case-summary>.md`, with the `name` from each affected `package.json` and the bump type in the front matter. `pnpm check:changed` validates it.
- For a package whose version is `0.x`, use `patch` for every compatible change, including a new feature or a redesign. Use `minor` only for a breaking change. Do not use `major` unless the user explicitly asks for the `1.0.0` release. See [bump types](docs/repository-workflow-contract.md#bump-types).
- Pull request titles: `<type>(<scope>): <description>`, with a Conventional Commit type and a lowercase scope from the contracts.
- In a pull request description, add `Closes <identifier>` for each fully resolved Linear issue and `Refs <identifier>` for each partly addressed one. Record validation there: revision, commands, results and checks not performed. Never include secrets.
- In pull request, commit and issue text, put `@` text that is not a mention in backticks (`@delino/ui`). `Co-Authored-By:` addresses stay unquoted.
- After you address review comments and push, resolve the review threads. Without an explicit scope inside a pull request, work within that pull request.
- Use `gh` for github.com, outside the sandbox through the approval flow.

## Issues

- Keep pending work out of repository documentation. File each task, follow-up or outstanding verification in <https://linear.app/delinoio/team/PLAN>. Keep requirements and repeatable procedures in the owning contracts.
- Track other development work in <https://linear.app/delinoio/team/ENG>. File issues created by automated processes in <https://linear.app/delinoio/team/AI>. GitHub Issues are disabled; direct customer support and user issue reports to <support@delino.io>. Write issues in English and follow [the issue tracker contract](docs/repository-issue-tracker-contract.md) for titles and sections.
