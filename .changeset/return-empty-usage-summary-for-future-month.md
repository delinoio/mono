---
"@servers/accounts-api": patch
---

Return an empty usage summary for a UTC month that is later than the current month of the API clock. Before this change, the summary could show usage that was stored for that month, for example after a clock correction.
