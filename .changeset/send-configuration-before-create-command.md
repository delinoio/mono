---
"ownsand-api": patch
---

Queue the device configuration before a create command when the agent has not received the limits that placement used. A create that fits a just-raised limit no longer ends as `CREATE_FAILED` because the agent still holds the previous limits.
