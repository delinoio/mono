---
"ownsand-cli": minor
"ownsand-sdk": minor
---

Create sandboxes without a maximum lifetime: omit `--max-ttl` in the CLI or `maxTtl` in the SDK. `--idle-ttl` and `idleTtl` stay required and are then at most 7 days. The CLI rejects an empty or zero `--max-ttl`.
