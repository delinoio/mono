---
"delino-accounts": patch
---

Stop reading a list when the server returns a continuation token that the list already used. The loaded rows stay with the retryable "Some items did not load" notice, and "Try again" reads the list again from the first page instead of looping forever.
