---
"ownsand-agent": patch
---

On Windows, DNS forwarding for a guest now keeps the network interface of an IPv6 link-local DNS server of the host, so record types such as `SOA`, `CAA` and `PTR` reach that server.
