---
"ownsand-agent": patch
---

Keep `/1` routes whose outgoing interface is unknown in the blocked set of `OUTBOUND` sandboxes. Before, two such routes, for example routes that refer to nexthop objects only by `nhid`, counted as a default route and guests could reach their prefixes.
