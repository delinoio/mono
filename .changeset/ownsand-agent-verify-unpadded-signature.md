---
"ownsand-agent": patch
---

The `release-manifest verify` and `sign` commands, and the signature check of `add-release`, now accept an unpadded base64 `.sig` file. Before, they accepted only the padded form, although the agent accepts both. A signature with another length, malformed data, or a signature of a key that is not built into the agent is still refused.
