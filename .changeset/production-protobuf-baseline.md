---
"@delino/accounts-protos": minor
"@delino/ownsand-protos": minor
"@delino/sandcrew-protos": minor
"@delino/sandrun-protos": minor
"@apps/delidev": patch
"@apps/console": patch
"@console/sandrun": patch
"@console/sandcrew": patch
"@console/ownsand": patch
"@servers/sandrun-api": patch
"@servers/sandcrew-api": patch
"@servers/ownsand-api": patch
"ownsand-agent": patch
"ownsand-sdk": patch
---

Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
