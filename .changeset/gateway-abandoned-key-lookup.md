---
"@apps/gateway": patch
"@apps/console": patch
"delino-gateway": patch
---

Cancel an in-progress virtual key policy read when returning to the workspace scope on Policies, so its loading state and error stay out of the workspace policy.
