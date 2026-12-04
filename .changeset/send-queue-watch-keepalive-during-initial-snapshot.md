---
"sandrun-api": patch
---

Send queue watch keepalives while the initial snapshot read is in progress. A stalled first database read no longer leaves an admitted watch silent until a proxy or client idle timeout closes it.
