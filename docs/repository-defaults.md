# Repository Defaults

## Purpose

This document defines default technology choices and repository workflow defaults for new repository work when a more specific project or domain contract does not already choose a different approach.

## License

Repository-owned source, package metadata and future release artifacts use Apache-2.0. Backend services under `servers/`, the OwnSand device agent (`cmds/ownsand-agent/`) and the OwnSand guest helper (`cmds/ownsand-guest/`) use FSL-1.1-ALv2. Preserve the original licenses and copyright notices of imported code and bundled fonts. See `docs/repository-license-contract.md`.

## Default Technology Choices

- New persisted entities should use UUID v7 identifiers by default. Use another identifier shape only when there is a documented compatibility, storage, protocol, or product reason.
- AI-based search should use Cloudflare AI Search by default. Use another search backend only when the project contract documents the reason and migration boundary.
- When a new project does not specify its primary language, default to Golang.
- Build tooling should prefer the Rspack family when it fits the runtime and deployment target, including Rsbuild and Rspress for app and documentation surfaces.
- Static sites under `apps/` should use Rsbuild/Rspress-style toolchains and deploy to Cloudflare Pages by default. Any exception must be documented in its project contract.
- Backend services under `servers/` should deploy to the shared VPS by default, as containers behind its Caddy reverse proxy. The VPS can run at any hosting provider; the deployment needs only SSH access, a public IPv4 address and an inbound firewall. Any exception must be documented in its project contract.
- Business flows should use Connect RPC rather than Tauri-specific bindings. Frontend server state should use React Query when it is available, with [`@connectrpc/connect-query`](https://github.com/connectrpc/connect-query-es) for Connect RPC.
- Persistent relational databases should use PlanetScale Postgres by default. Any exception must be documented in its project contract.
- File handling should use Cloudflare R2 for object storage plus signed URLs for upload and download access by default. Use another storage or access pattern only when the project contract documents the reason, trust boundary, and migration considerations.
- Product analytics should use PostHog Cloud by default. Use another product analytics service only when the project contract documents the reason.
- Observability data (metrics, logs and traces), dashboards and alerts should use self-hosted Grafana by default. Servers send telemetry over OTLP to the endpoint in the standard `OTEL_EXPORTER_OTLP_ENDPOINT` variable, and its value is in the Infisical `prod` folder of the server ([server production configuration](repository-environment-contract.md#server-production-configuration)). The repository records no endpoint address. Use another observability backend only when the project contract documents the reason.
- Error tracking should use GlitchTip by default, through the Sentry SDK of the language. The `SENTRY_DSN` environment variable holds the DSN, which includes the GlitchTip address, and an empty value turns error tracking off. Like the OTLP endpoint, the value of a server is in its Infisical `prod` folder, and the repository records no DSN. Use another error tracking service only when the project contract documents the reason.
- Continuous profiling should use self-hosted Grafana Pyroscope by default, next to the self-hosted Grafana that shows the profiles. Go servers push profiles through the Pyroscope Go SDK to the address in the `PYROSCOPE_SERVER_ADDRESS` environment variable, and an empty value turns profiling off. Pyroscope has no authentication of its own, so Cloudflare Access protects it, and the servers send a Cloudflare Access service token in the `PYROSCOPE_CF_ACCESS_CLIENT_ID` and `PYROSCOPE_CF_ACCESS_CLIENT_SECRET` variables. Like the OTLP endpoint, the value of a server is in its Infisical `prod` folder, and the repository records no address. Use another profiling backend only when the project contract documents the reason.

## Repository-Wide Rules

These rules are not defaults; project and domain contracts must not deviate from them.

- Authentication uses one shared Logto tenant for all Delino-hosted services. Self-hosted Gateway installations manage local identities under the [Gateway contract](servers-delino-gateway-contract.md). A project may accept another credential for programs, devices or short-lived capabilities that it issues after validating another accepted credential only when the documented exceptions in `docs/repository-auth-contract.md` list it. See `docs/repository-auth-contract.md`.
- User charges use USD with 0.000001 USD precision. See `docs/repository-billing-contract.md`.
- Account management and billing for every Delino-hosted service use `delino-accounts`. See `docs/repository-auth-contract.md`, `docs/repository-billing-contract.md` and `docs/project-delino-accounts.md`.
- Metrics, logs and traces are instrumented with the OpenTelemetry SDK. Go code keeps `log/slog` and Rust code keeps `tracing` as the logging API, and sends the log records to the OpenTelemetry SDK through its log bridge. The observability backend that receives this data is a default; see [Default Technology Choices](#default-technology-choices).
- The shared Go server telemetry package writes `telemetry_export_failed` and `telemetry_shutdown_failed` at error level to standard output only. A failed or rejected delivery of an error report to GlitchTip also writes `telemetry_export_failed`. A delivery is rejected when its final response does not have a 2xx status; a redirect that the HTTP client follows is not a final response. A delivery that gets no response has the class `transport`, unless its deadline passed (`deadline_exceeded`) or it was canceled (`canceled`), and a rejected delivery has the class `unclassified`. A failed or rejected upload of a profile to Pyroscope, and a profile that the Pyroscope SDK could not collect or had to drop, also write `telemetry_export_failed`. These records carry a fixed `error_class` value (`deadline_exceeded`, `canceled`, `transport` or `unclassified`). Collector response text, endpoint details, the DSN and the Pyroscope address stay out of these records. A standard output that takes no more data does not hold the shutdown of the package: it waits for the `telemetry_shutdown_failed` write until the shutdown context is done and then at most 100 milliseconds more, and returns the same errors. The record is lost when the process exits before the output takes it. After a shutdown of the package sent the queued error reports, a later or overlapping shutdown whose context is not done reports no error for them, so it records no `deadline_exceeded` for a deadline that did not pass, unless another shutdown aborted the delivery. A telemetry setup that fails leaves the route of later OpenTelemetry SDK errors as it was before the attempt.
- For OTLP/HTTP logs, the shared Go server telemetry package uses a valid `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` first. If that endpoint is unset, blank, or malformed, or its explicit port is outside 1-65535 (port 0 is invalid), the package can use `OTEL_EXPORTER_OTLP_ENDPOINT` after trimming surrounding ASCII whitespace and appends `/v1/logs` to its base path.

### Frontend design rules

- Frontend work in `apps/` follows the Toss Design Guidelines for UX and UI decisions on web and mobile surfaces.
- When a form has a single critical input, that input receives focus when the form is shown.
- Every dialog closes with the `Esc` key.

### Rust crates and distribution

- Crate names follow project IDs when possible. Prefer minimal default features and keep optional capabilities opt-in for size-sensitive crates. Keep proc-macro crates separate from runtime crates.
- Test cleanup removes only the directory that the fixture owns, never the process-wide temporary directory or sibling fixtures.
- Document release platforms, credentials, licensing and acceptance checks in the owning project contract before implementing a new publication channel.

### Command-line output and shell scripts

- CLI and operator-facing logs enable ANSI color by default and offer a documented flag or environment variable to turn it off.
- Shell scripts use `$(...)` for command substitution, never backticks, quote every file path, and quote and escape every dynamic value to prevent command injection and parsing bugs.

## Documentation Requirements

- Project index docs must record deviations from these defaults in `Cross-Domain Invariants` or `Change Policy`.
- Domain contract docs must record deviations in the relevant `Runtime and Language`, `Storage`, `Security`, `Build and Test`, or `Dependencies and Integrations` sections.
- The root `AGENTS.md` must stay aligned with this document when these defaults change.

Instruction-file updates in this requirement apply only to changes in development procedures, directory ownership or repository/domain development rules under the [instruction-update policy](README.md#instruction-update-policy); ordinary behavior and validation changes update the owning contracts and validation records.

## Repository Workflow Defaults

- Newly created pull requests must use Conventional Commit-style titles with a required scope: `<type>(<scope>): <description>`.
- Pull request title scopes should use stable lowercase project, component, domain, or tooling identifiers from repository contracts when one applies.
- Pull request titles must not omit the scope and must not use bracket-style project prefixes.
- Root `pnpm install` must support linked worktrees when the effective Git hooks path resolves to the repository's shared common-directory hooks directory, without overriding an unrelated custom hooks path. Source archives and other workspaces without Git metadata skip hook installation without running project preparation.
- See the [project catalog](README.md#project-catalog) for the complete list of registered projects. The public documentation application is `delino-docs`. `.github/workflows/deploy.yml` deploys the servers and static sites selected by pending changesets; see `docs/repository-workflow-contract.md`. New projects must define their own development, validation and publication contracts before implementation.

## References

- `docs/README.md`
- `docs/repository-auth-contract.md`
- `docs/repository-billing-contract.md`
- `docs/project-template.md`
- `docs/domain-template.md`
- `AGENTS.md`
