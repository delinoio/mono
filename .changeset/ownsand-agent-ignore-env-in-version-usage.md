---
"ownsand-agent": patch
---

`ownsand-agent version` no longer reads the agent environment, so a valid `OWNSAND_AGENT_STATE_DIR` no longer appears as the `--state-dir` default in the usage text of `version --help` and `version --bogus`.
