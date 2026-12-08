---
"ownsand-agent": patch
---

Keep temporary write intents in the guest helper when a startup directory listing or canonical record lookup fails. The canonical name stays reserved, so a retry with the same write ID fails with `unavailable` and cannot truncate the only copy of the intent; the next startup settles it.
