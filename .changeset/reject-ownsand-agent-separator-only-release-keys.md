---
"ownsand-agent": patch
---

Reject a nonblank `OWNSAND_AGENT_RELEASE_PUBLIC_KEYS` value that holds only separators and whitespace. The agent now stops with a configuration error that names the setting.
