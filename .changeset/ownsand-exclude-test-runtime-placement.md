---
"@servers/ownsand-api": patch
---

Exclude devices that run the nonisolating `process` test runtime from sandbox placement. A test stack can allow them with `ALLOW_TEST_RUNTIME_PLACEMENT=true`.
