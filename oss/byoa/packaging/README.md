# Packaging

BYOA has no published package yet. The [project index](../../../docs/project-byoa.md#open-decisions) records the open decisions about the release channels.

Build the command from a checkout at the repository root:

```sh
go build -trimpath -ldflags "-X main.version=0.1.0" -o byoa ./oss/byoa/cmd/byoa
```

A distribution of the command must contain `LICENSE`, `NOTICE`, the license of the Go toolchain and the licenses of the linked Go modules.
