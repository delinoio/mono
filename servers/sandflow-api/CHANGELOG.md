# @servers/sandflow-api

## 0.0.3

### Patch Changes

- e7f8c84: Call the workflow manager by the same name as the console in the error for a missing decision.

## 0.0.2

### Patch Changes

- a53e54f: Fix punctuation and spelling in API error messages.
- 624f3d9: Let product services list only the organizations that a user can access in that product. Check delegated execution separately from direct access.
- 5c9b181: Allow Delino Console as the default browser origin for SandCrew, SandFlow and Gateway Cloud. Remove the old web app origins from development and production defaults.
- da01045: Run scheduled and pending workflows in a Rust worker that can resume existing runs and scale separately from the Go API.
- 56e5947: Load the SandFlow editor in Console with the selected organization. Support Accounts authorization for private workflows and background execution. Report first use after a workflow save commits.
- a2d6618: Update `github.com/jackc/pgx/v5` to 5.14.0 (GHSA-w722-7wvf-5whx,
  GHSA-xj8m-whmx-jxhc, GHSA-6h54-xp68-7vc5).
- 0d95751: Update the container base image from Debian 12 to Debian 13.

## 0.0.1

### Patch Changes

- d20cdd7: Author and monitor durable TypeScript and goal workflows, recover failed steps and manage workflow memory.
- c2c44a1: Share the CORS handling of the OwnSand, SandCrew, SandFlow and SandRun APIs. The responses do not change.
