---
"sandrun-api": patch
---

Update the OwnSand Go SDK file read path used by SandRun. On local request validation failure, `ReadFileFrom` returns the requested nonnegative offset with the validation error. It sends no request and calls no writer.
