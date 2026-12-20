---
"@servers/accounts-api": patch
"@servers/sandrun-api": patch
"@servers/ownsand-api": patch
---

Reject an internationalized hostname in its Unicode spelling in browser origin settings at startup and ask for the Punycode spelling, because a browser sends the Punycode form in the `Origin` header and a Unicode origin never matched it.
