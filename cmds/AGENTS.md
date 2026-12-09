# cmds instructions

- Owning contracts: [the documentation catalog](../docs/README.md) lists the project index and foundation contract of each command.
- Keep command boundaries, configuration schemas and integration boundaries with `apps/` and `servers/` documented in the owning contract and synchronized with the code.
- Log each step with structured events so that a failure can be diagnosed; never log secret values.
- `cmds/ownsand-agent/` and `cmds/ownsand-guest/` are FSL-1.1-ALv2; the rest of `cmds/` is Apache-2.0. A new FSL-1.1-ALv2 directory, or a move of code across that boundary, needs an explicit relicensing decision ([licensing](../docs/repository-license-contract.md)).
