---
"sandrun-api": patch
---

Reserve a client address token before personal API key validation so concurrent invalid requests respect the burst limit. Return the token for valid keys and storage errors.
