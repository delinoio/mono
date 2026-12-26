---
"@servers/ownsand-api": patch
---

Keep the billing pause ownership of a sandbox when the control plane receives an agent's rejection of a caller pause but fails to record it. Billing can then resume the sandbox after recovery.
