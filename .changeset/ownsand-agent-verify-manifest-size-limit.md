---
"ownsand-agent": patch
---

The `release-manifest verify` command now rejects a manifest larger than the 1 MiB limit that the agent downloads, even when its signature and structure are valid. Before, `verify` accepted such a manifest, although the agent would refuse it. A manifest at or below the limit still verifies.
