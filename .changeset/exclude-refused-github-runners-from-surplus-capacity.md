---
"sandrun-api": patch
---

Stop counting a GitHub runner whose removal GitHub refused as spare capacity during a surplus check. A refusal no longer causes removal of the last idle runner that the warm reserve or queued requests need.
