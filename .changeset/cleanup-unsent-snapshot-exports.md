---
"@servers/ownsand-api": patch
---

Clean up snapshot export parts when the control plane releases a claim after a failed command send or an unknown claim commit outcome. The final sweep waits for issued upload URLs to expire.
