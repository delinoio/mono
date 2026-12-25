# Packaging

The relay has no release yet. Build the command from a checkout of the repository:

```sh
CGO_ENABLED=0 go build -trimpath -o delidev-relay ./oss/delidev/cmd/delidev-relay
```

Keep `oss/delidev/LICENSE` and `oss/delidev/NOTICE` with each copy that you distribute. Include the license files of the Go toolchain and of the linked Go modules.
