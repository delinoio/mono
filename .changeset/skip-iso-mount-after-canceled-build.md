---
"ownsand-agent": patch
---

Skip the ISO attachment when the Windows image build is canceled while it reads the attach state. The build releases the ISO path lock and returns the cancellation error without running the mount command.
