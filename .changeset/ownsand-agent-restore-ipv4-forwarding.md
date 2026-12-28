---
"ownsand-agent": patch
---

Limit Linux IPv4 forwarding enabled by the agent to sandbox traffic, existing forwarded interfaces and traffic switched within each bridge. Restore the host's earlier settings after the last sandbox detaches or during host cleanup. Forwarding enabled by earlier agent versions without an ownership marker is treated as host-owned until it is reset or the host reboots.
