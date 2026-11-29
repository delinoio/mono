---
"sandrun-api": patch
---

Clean up starting runners when retention has removed their bound requests. Preserve sandbox IDs returned by in-flight creates so cleanup can delete the correct sandbox.
