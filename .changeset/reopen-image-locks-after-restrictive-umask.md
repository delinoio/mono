---
"ownsand-agent": patch
---

Give the image build and publication lock files owner read and write access on Unix, even under a restrictive umask. The agent repairs a lock that an earlier version left without owner access, so later image builds and sandbox creates can open it again.
