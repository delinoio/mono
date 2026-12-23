---
"@servers/ownsand-api": patch
---

Delete a detached snapshot, and the templates that reference it, when failed export verification removes its last backing. A snapshot with a registered copy stays. A snapshot also stays while a sandbox is being created from it, and it is deleted afterwards if no copy results. Records that an earlier release left without any backing are deleted on the first verifier pass after the deployment.
