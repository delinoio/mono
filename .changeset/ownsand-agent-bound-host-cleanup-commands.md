---
"ownsand-agent": patch
---

Bound each stale tap deletion and the nftables table deletion of the host clean-up with its own deadline, so a hung `ip` or `nft` command no longer blocks the agent start, reset and device removal.
