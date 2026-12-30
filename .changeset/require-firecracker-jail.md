---
"ownsand-agent": minor
---

Require a per-VM jail for every Linux Firecracker sandbox, including guests without networking. Unprivileged direct launch is no longer available. Run the agent as a root service with the documented jail capabilities and reserved VM identities. The launcher also sets `no_new_privs` before starting Firecracker.
