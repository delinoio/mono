---
"@servers/ownsand-api": patch
---

Return the created organization when the lookup after an unknown `COMMIT` outcome finds it but ending the lookup transaction fails. Before, the request returned `INTERNAL`, so a client retry could create a second organization.
