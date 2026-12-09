# protos instructions

- After a schema change, run `pnpm install` and `scripts/protos.sh generate`, and commit the schemas with the generated Go and TypeScript bindings. Never edit generated `*.pb.go`, `*.connect.go` or `*_pb.ts` files.
- Each `protos/delino/<name>/` is also the TypeScript package `@delino/<name>-protos`; consumers depend on it with `workspace:*` and never generate bindings themselves. A new schema directory that needs TypeScript bindings adds such a package and a target in `scripts/protos.sh`.
- Owning contracts: [the documentation catalog](../docs/README.md).
