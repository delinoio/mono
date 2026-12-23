---
"ownsand-agent": patch
---

Count a failed create whose VM stop is not confirmed against the device limits. The agent now reserves its vCPUs, memory, disk and macOS guest slot until the cleanup succeeds, also across a restart. Previously, later creates could exceed the configured limits.
