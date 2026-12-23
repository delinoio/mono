---
"sandrun-cli": patch
---

Windows sync now creates directory links for a chain of symbolic links to a directory. It reports and retries a link whose chain has a link that the guest could not create.
