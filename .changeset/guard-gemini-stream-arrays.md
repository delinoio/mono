---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Apply response guard rules to assembled Gemini stream text in both JSON arrays and server-sent events. Keep the original response format when masking and return unchanged bytes when no rule matches.

Remove token log probabilities, grounding metadata, and citations for candidates whose text is masked.
