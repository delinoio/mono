---
"@servers/ownsand-api": patch
---

Keep the configuration as the first message of an agent channel when a device removal arrives during the initial configuration send. The clean-up command and the close now follow the configuration, and a failed configuration closes the channel without a clean-up command.
