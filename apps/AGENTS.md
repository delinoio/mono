# apps instructions

- Owning contracts: [the documentation catalog](../docs/README.md) lists the project index and foundation contract of each app.
- Keep user-visible text in the app's source catalog `i18n/messages/en.json` (Rspress apps: also `docs/en/`), never in components. After changing source text, run `pnpm i18n:translate` and commit the reviewed translations; when it cannot run, write the translations by hand and say so in the pull request. Follow [the localization contract](../docs/repository-localization-contract.md).
- When you change an app that has an `e2e/` suite, update the suite and run `pnpm check:changed --e2e`. Follow [the e2e contract](../docs/repository-e2e-contract.md).
- Follow the Toss Design Guidelines for UX and UI decisions. Focus the single critical input of a form when the form is shown. Every dialog closes with `Esc`.
- Prefer Connect RPC for business flows over Tauri-specific bindings, and React Query with `@connectrpc/connect-query` for server state.
