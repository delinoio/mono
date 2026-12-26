---
"@servers/gateway-api": patch
"delino-gateway": patch
---

Content rules now examine tool call arguments in the same way in all encodings, including object keys, numbers and literals. A rule can now block or mask arguments that it ignored before, for example Anthropic `input` and Gemini `args`. A mask that cannot keep the arguments valid JSON blocks the call with status 403.
