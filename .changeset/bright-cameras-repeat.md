---
"delino-gateway": minor
"@servers/gateway-api": minor
---

This breaking change rejects the next full monitor.configure request when a saved rule contains an undeclared Dimension or Metric; use monitor.get to find and clear or correct those values before reconfiguring.
