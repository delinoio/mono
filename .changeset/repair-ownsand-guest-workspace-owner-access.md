---
"ownsand-agent": patch
---

Uploads on a Linux or macOS guest now succeed when an earlier helper left a private write workspace without owner access, for example after it started under `umask 0200`. The helper restores mode `0700` on its own owner-only workspace and keeps rejecting every other entry without a change.
