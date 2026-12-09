# crates instructions

- Keep crate names aligned with project IDs. Document behavior in the project index and crate contract before large implementation changes.
- Prefer minimal default features; keep optional capabilities opt-in for size-sensitive crates. Keep proc-macro crates separate from runtime crates.
- Test cleanup removes only the directory that the fixture owns, never the process-wide temporary directory or sibling fixtures.
