---
"ownsand-agent": patch
---

Reject a guest supervisor reply that is decoded after the startup or signal deadline, so a late reply that becomes ready together with the timer no longer counts as a timely answer.
