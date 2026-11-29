---
"sandrun-cli": patch
---

Reject API keys and tokens that contain invalid HTTP header characters before sending a request. Report the credential source and formatting problem without exposing the credential or retrying an exec.
