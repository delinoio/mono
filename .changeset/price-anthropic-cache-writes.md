---
"delino-gateway": patch
"@servers/gateway-api": patch
"@apps/delino-docs": patch
---

Price Anthropic cache writes by their lifetime. Without `CacheWriteUSD`, a 5-minute write now costs 1.25 times the input price instead of the input price. A 1-hour write now costs 2 times the input price, or `CacheWriteUSD` if that is higher. Before, `CacheWriteUSD` priced 1-hour writes. Records that were settled before the upgrade keep their amounts.
