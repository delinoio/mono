---
"@servers/ownsand-api": patch
---

End the snapshot download eligibility of an import when its wait expires or the server accepts its terminal result, instead of when the waiting goroutine clears it.
