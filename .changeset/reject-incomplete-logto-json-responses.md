---
"accounts-api": patch
---

Logto token and user lookups now accept a response body only when it holds exactly one JSON value within the 1 MiB bound. Trailing non-whitespace data, a body that ends early, and an oversized body now fail with the existing "response is not valid" errors, where before the first value was used and the rest was ignored.
