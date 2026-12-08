---
"sandrun-cli": patch
---

Honor cancellation and the deadline of the invocation during the first read of the stored Logto credentials in command setup. On Windows, a store lock that another process holds no longer keeps a command pending for up to 30 seconds after an interrupt; setup returns the context error before it sends any request.
