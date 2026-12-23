---
"ownsand-agent": patch
---

On Windows, gateway DNS forwarding no longer uses a host DNS server in `fec0::/10`. Before, only the servers in `fec0::/16` were excluded.
