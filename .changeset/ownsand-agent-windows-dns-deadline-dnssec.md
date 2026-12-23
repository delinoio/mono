---
"ownsand-agent": patch
---

The Windows gateway DNS forwarder now spends at most 2 seconds on one host DNS server, including a TCP retry, and keeps the DNSSEC OK (DO) bit of a guest query, so the guest can receive DNSSEC records.
