---
"ownsand-agent": patch
"ownsand-cli": patch
"sandrun-cli": patch
---

Share one atomic file replacement across the agent state, the guest write records, the credential file and the `sandrun` settings file. The `sandrun` settings file is now synced before the rename and retries a blocked rename on Windows for up to 2 seconds. The agent retries a blocked Windows rename until a 1-second deadline.
