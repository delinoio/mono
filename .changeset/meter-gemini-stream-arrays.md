---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Meter Gemini `:streamGenerateContent` responses that arrive as one JSON array from their final cumulative usage summary, keep the reservation of a priced Gemini stream without readable usage until `usage.reconcile`, and refuse Gemini `alt` and `$alt` values other than `json`, `json;enum-encoding=int` and `sse`.
