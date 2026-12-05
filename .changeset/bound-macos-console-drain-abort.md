---
"ownsand-agent": patch
---

Bound the macOS console drain abort so a stalled console log write cannot hang a VM stop, and keep an abandoned drain from writing into a later attempt's log.
