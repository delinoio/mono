---
"@apps/ownsand": patch
---

Stop **Show more** on the sandbox list when a successful page repeats a continuation token that the loaded chain already used. The list keeps each loaded row once, shows an error notice with **Try again** that reads the list again from the first page, and pauses polling and automatic refresh while the repeated token stays.
