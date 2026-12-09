# internal instructions

- Only generic Go packages that several projects or components of this repository share belong here ([shared internal packages](../docs/repository-workflow-contract.md#shared-internal-go-packages)). Project-specific code stays in its project, code for external users goes to `go/`, and code that only servers share goes to `servers/internal/`.
- Add each new package to the package table of that contract in the same change.
