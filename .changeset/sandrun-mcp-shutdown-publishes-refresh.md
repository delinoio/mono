---
"sandrun-cli": patch
---

Wait up to 10 seconds at a graceful `sandrun mcp` shutdown for a refreshed Logto credential that is still being stored, so a rotation that the issuer already accepted is no longer lost when the credential store is briefly locked.
