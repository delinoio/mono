# CI script instructions

- Follow [the workflow contract](../../docs/repository-workflow-contract.md). Each script here has a `*.test.mjs` fixture suite; change behavior together with its fixtures.
- Resolve paths against the repository root (`git rev-parse --show-toplevel`), never the invoking directory.
