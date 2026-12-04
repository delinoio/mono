---
"sandrun-api": patch
---

Keep a Devin claim held when the operator message of a given-up session fails with a 429 or 5xx answer, so a later claim poll retries the message before the release. The retry ends after the release grace.
