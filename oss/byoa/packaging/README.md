# Releases

`byoa` has no published release. The [project index](../../../docs/project-byoa.md#open-decisions) lists the distribution channels as an open decision.

To build the command with a version, run this command at the repository root:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=0.1.0" -o byoa ./oss/byoa/cmd/byoa
```

A distribution must include `LICENSE`, `NOTICE`, the license of the Go toolchain and the licenses of the linked Go modules. See the [license contract](../../../docs/repository-license-contract.md#distribution).
