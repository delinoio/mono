---
"ownsand-sdk": patch
---

Keep a pending exec sandbox state lookup live when its deadline timer wakes before the recovery window ends. The SDK now waits for the remaining time, so a timely `DELETED`, `FAILED` or `PAUSED` reply still reaches exec recovery. A lookup that outlasts the window is still canceled, and the caller's abort reason still wins.
