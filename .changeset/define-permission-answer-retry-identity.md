---
"sandcrew-console": patch
---

Add a retry identity (`client_message_id`) to permission answers. The console reuses it when a failed answer is retried, so a repeated answer returns the first result without applying twice. An answer under a new ID for an answered or settled permission request fails with `failed_precondition`.
