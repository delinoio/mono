---
"ownsand-cli": patch
"@servers/sandrun-api": patch
---

End relay exec recovery at the recovery cutoff when a stream that the agent did not accept ends cleanly, with a data path error that wraps the last failure. A peer-served attempt now resets the capacity-rejection window, and bytes that arrive after the idle deadline are dropped.
