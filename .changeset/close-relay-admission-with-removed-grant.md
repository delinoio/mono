---
"ownsand-agent": patch
---

Stop accepting relay responses for a grant as soon as the agent removes it because of a revocation, a replacement, the stream deadline or the loss of the agent channel. Before, a response accepted while the agent ended the grant's streams could reach the caller in place of the expected session end.
