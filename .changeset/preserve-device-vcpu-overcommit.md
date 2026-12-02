---
"@delino/ownsand-protos": patch
"ownsand-api": patch
"ownsand-cli": patch
---

`ownsand device set-limits` preserves the vCPU overcommit percentage in effect when the API writes the new limits if you omit `--vcpu-overcommit`. Deploy the API before publishing the CLI so both support preservation.
