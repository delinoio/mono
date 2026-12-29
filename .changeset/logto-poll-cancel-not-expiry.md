---
"delino-cli": patch
"delino-gateway": patch
---

Report an interrupt during `login` as an interrupt. An interrupt that arrived while the CLI checked a poll response could end the sign-in with a message that the device code expired.
