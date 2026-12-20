---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

Reset the count of consecutive failed peer sessions of an exec when it handles a paused event, so failures before a pause and after the resume no longer add up to a data path error.
