---
"ownsand-sdk": patch
---

`Sandbox.readFile` now returns the exported `FileReadStream` type, whose iterator is an async generator. The documented `iterator.throw(value)` and `iterator.return()` calls type-check without a non-null assertion. The runtime behavior is unchanged.
