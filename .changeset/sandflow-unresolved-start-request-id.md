---
"@apps/console": patch
---

Keep an unresolved SandFlow start request ID and its pending lock across workflow switches so an unchanged retry cannot run the same request twice.
