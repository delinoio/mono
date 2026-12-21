---
"ownsand-agent": patch
---

Keep the host network resources when `ownsand-agent reset` cannot take the enrollment lock. The reset no longer deletes the tap devices and firewall rules of a VM whose stop it has not confirmed, and it still prints the retry message and exits with status 1.
