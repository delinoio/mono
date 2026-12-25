---
"@servers/sandrun-api": patch
---

Stop telling the caller that a runner profile template is missing when OwnSand reports a `not_found` that does not prove absence. Profile create and update now return `internal` for that case and keep `invalid_argument` for a confirmed absence or a guest OS mismatch.
