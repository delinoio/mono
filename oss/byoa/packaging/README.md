# Packaging

The command `byoa` is released on GitHub Releases as `byoa@<version>`. To release it, add a changeset that names `byoa` and run the Deploy workflow. The [release section](../../../docs/cmds-byoa-foundation.md#release) of the command contract lists the platforms and files.

The npm packages and the Rust crate have no release yet. See the [open decisions](../../../docs/project-byoa.md#open-decisions).

Build the command from a checkout at the repository root:

```sh
go build -trimpath -ldflags "-X github.com/delinoio/mono/oss/byoa/cmd/byoa/internal/version.Version=0.1.0" -o byoa ./oss/byoa/cmd/byoa
```

A distribution of the command must contain `LICENSE`, `NOTICE`, the license of the Go toolchain and the licenses of the linked Go modules. Each GitHub Release has these files.
