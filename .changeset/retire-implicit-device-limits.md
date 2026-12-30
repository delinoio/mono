---
"@servers/ownsand-api": minor
"ownsand-sdk": minor
"delino-cli": minor
"@servers/sandrun-api": patch
"@console/ownsand": patch
"@apps/console": patch
---

OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.
