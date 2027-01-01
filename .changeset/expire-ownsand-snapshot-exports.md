---
"@servers/ownsand-api": patch
"@delino/ownsand-protos": patch
"ownsand-agent": patch
---

Fail unfinished snapshot exports after seven days and clean up their uploaded parts. Bind upload URL requests to the attempt ID so a retry can use the same agent channel without interrupting other exports.
