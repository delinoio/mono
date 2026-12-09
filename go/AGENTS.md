# go instructions

- Only Go packages that external users import belong here ([public Go packages](../docs/repository-workflow-contract.md#public-go-packages)). Repository-only code stays in its project directory; generated bindings stay under `protos/`.
- Import paths and exported identifiers are a public interface. Mark a change that moves, renames or removes them as breaking.
