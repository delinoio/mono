---
"sandcrew-bridge": patch
---

Keep the session running when an agent event holds invalid UTF-8. The bridge replaces invalid bytes in raw JSON fields with U+FFFD. An event that still cannot be encoded becomes one `ACP_PROTOCOL_ERROR` and no longer stops the bridge with exit code 3.
