# GitHub workflow instructions

- Follow [the workflow contract](../docs/repository-workflow-contract.md). `scripts/ci/plan.test.mjs` checks the job wiring (`ci-result`, `job_outputs`, `timeout-minutes`); `pnpm check:changed` runs it and actionlint.
- Manual validation uses the selected revision comparison; do not add a full manual mode.
- Suppress a zizmor finding only with an inline `# zizmor: ignore[<audit>]` comment that explains why it does not apply.
- Keep `deploy.yml` the only workflow that consumes changesets, and keep exactly the deployment environments `static-sites`, `servers` and `releases`. Build jobs never reference a deployment environment or a secret; a job with a secret runs no build.
- Add release workflows only with an owning project contract and explicit credential boundaries.
