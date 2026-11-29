---
"ownsand-cli": patch
---

Preserve one-time secrets on standard output when a closed standard error pipe prevents OwnSand from writing metadata on Linux or macOS. The command exits with status 1 after it prints the secret.
