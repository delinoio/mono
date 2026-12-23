---
"ownsand-agent": patch
---

Reject a Windows disk that is not a fixed or dynamic VHDX before the Hyper-V runtime opens it for growth. A differencing disk in an imported snapshot can name any parent path, including a UNC path, and the agent opened that path with its own account. The runtime now checks the provider subtype of the copy without opening its parents, and a create from a differencing disk fails as unsupported.
