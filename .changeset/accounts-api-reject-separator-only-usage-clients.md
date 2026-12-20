---
"@servers/accounts-api": patch
---

Stop the server at startup when `USAGE_SERVICE_CLIENTS` holds only separators, such as `,` or `, ,`, instead of starting with no client allowed to call `UsageService`. An unset, empty or whitespace-only value still means no client.
