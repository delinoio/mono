---
"ownsand-agent": patch
---

Store Windows ISO and drive-letter image build locks under Program Files. If the agent cannot verify the lock directory permissions, it stops the build and reports the directory path.

Older agents use a separate lock directory under ProgramData. Let any older image builds finish before you start a build with the updated agent on the same host.
