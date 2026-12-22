---
"@servers/accounts-api": patch
---

Give a new link to an unpaid billing account the full three-day grace period when the clock of the instance that creates it is behind the recorded billing decision. Before this change, the link could start suspended.
