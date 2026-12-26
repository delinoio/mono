---
"@servers/ownsand-api": patch
---

Revoke a session or relay grant again when an agent reports that it set one up after the control plane ended it, so the agent does not keep peer state or a grant slot for it.
