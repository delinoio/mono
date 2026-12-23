---
"@servers/accounts-api": patch
"@servers/gateway-api": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Record an error report delivery that ends with any non-2xx response, and give a
delivery that gets no response the `transport` error class.
