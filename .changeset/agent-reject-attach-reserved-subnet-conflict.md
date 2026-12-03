---
"ownsand-agent": patch
---

Reject a Linux sandbox attach when a host interface that is not a sandbox tap has an address inside the reserved sandbox subnet `172.30.0.0/16`. The error names the interface, the address and the subnet, and the agent changes no host state. Before this change, the firewall rules made such a host address unreachable.
