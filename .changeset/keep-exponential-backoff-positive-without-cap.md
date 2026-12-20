---
"ownsand-agent": patch
"@servers/ownsand-api": patch
"@servers/sandrun-api": patch
---

Keep exponential backoff delays positive when `Max` is omitted or not positive. A nonpositive `Max` now means no cap, so each step doubles with jitter and saturates at the largest duration instead of alternating with zero.
