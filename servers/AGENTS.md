# servers instructions

- Owning contracts: [the documentation catalog](../docs/README.md) lists the project index and foundation contract of each server.
- Source here is FSL-1.1-ALv2. Put generic Go code that only servers share in `servers/internal/<name>/` and register it in [the shared internal package table](../docs/repository-workflow-contract.md#shared-internal-go-packages). Code shared with apps or packages belongs outside `servers/` under Apache-2.0; moving server code there needs an explicit relicensing decision.
- Use `log/slog` and never log secrets or sensitive payloads.
- Read configuration from environment variables without a project or service prefix (`DATABASE_URL`, not `OWNSAND_DATABASE_URL`).
- A server deployed to the shared VPS declares a `deploy` field in its `package.json`, keeps a `Dockerfile` in its package root, listens on `ADDR` and serves `GET /healthz` ([deployment workflow](../docs/repository-workflow-contract.md#deployment-workflow)).
