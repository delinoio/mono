---
"ownsand-sdk": patch
---

A Connect error whose optional `cause` accessor throws no longer replaces the original failure during credential redaction. The SDK now rebuilds such an error without the unreadable cause and keeps its code, redacted message, metadata and details, so a `PermissionDenied` error stays `PermissionDenied` instead of surfacing the accessor failure as `Unknown`. Readable causes, redaction and the retry policy are unchanged.
