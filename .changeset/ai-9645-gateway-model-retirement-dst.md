---
"@apps/gateway": patch
"delino-gateway": patch
---

Keep the saved UTC offset when an edited model retirement time falls in a repeated local hour, and reject a repeated local time without a saved instant or a local time skipped by a clock change with a localized field error before sending the update.
