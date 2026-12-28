---
"@servers/lino-api": patch
"@delino/lino-protos": patch
---

Limit how quickly each signed-in user can make Lino requests and how many large uploads and downloads can run at once. The API returns a typed rate-limit error when a request exceeds a limit.
