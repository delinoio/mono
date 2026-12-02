---
"sandcrew-console": patch
---

Fail a complete-list read when the server repeats a nonempty continuation token. Before, the console treated the rows read so far as the whole list, which could send the user to the organization picker and clear the saved organization. The console now shows the error with a retry and keeps the route and the saved organization.
