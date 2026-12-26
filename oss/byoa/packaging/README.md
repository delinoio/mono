# Packaging

The `byoa` command is released on GitHub Releases as `byoa@<version>`. To release it, add a changeset that names `byoa` and run the Deploy workflow. The [release section](../../../docs/cmds-byoa-foundation.md#release) of the command contract lists the platforms and files.

The packages `@delino/byoa-protocol`, `@delino/byoa-react` and `@delino/byoa-tauri` are released on npm and share one version. To release them, add a changeset that names the changed packages and run the Deploy workflow. See [npm packages](../../../docs/repository-workflow-contract.md#npm-packages).

The Rust crate has no release yet. See the [open decisions](../../../docs/project-byoa.md#open-decisions).

Build the command from a checkout at the repository root:

```sh
go build -trimpath -ldflags "-X github.com/delinoio/mono/oss/byoa/cmd/byoa/internal/version.Version=0.1.0" -o byoa ./oss/byoa/cmd/byoa
```

A distribution of the command must contain `LICENSE`, `NOTICE`, the license of the Go toolchain and the licenses of the linked Go modules. Each GitHub Release has these files.
