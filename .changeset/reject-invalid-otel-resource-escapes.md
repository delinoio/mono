---
"accounts-api": patch
"ownsand-api": patch
"sandrun-api": patch
---

Stop startup when an `OTEL_RESOURCE_ATTRIBUTES` value contains invalid percent encoding. The startup error names the variable and omits its contents.
