---
"sandrun-cli": patch
---

Fail a cleartext request of the default SandRun client at once when the proxy settings select a proxy, so the client never sends HTTP/1.1 for an `http://` origin.
