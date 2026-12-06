---
"ownsand-agent": patch
---

Keep the confirmed removal record until the end of the final cleanup when the volume stores it as `Agent.json` with a different case, so a failed deletion of another entry no longer loses the record that the retry needs.
