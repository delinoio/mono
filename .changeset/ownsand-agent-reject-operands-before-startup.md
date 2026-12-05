---
"ownsand-agent": patch
---

Reject a stray operand of `enroll`, `run`, `service launch run` and `service install` with a usage error and exit code 2 before the command reads the enrollment token, opens the state directory or starts the agent, so an operand no longer hides a later `--state-dir` flag.
