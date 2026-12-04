---
'ownsand-agent': patch
---

Keep unfinished sandbox cleanup retryable when the macOS agent runs without cgo. The fallback runtime no longer reports a delete as complete while the runtime files of the sandbox remain on disk.
