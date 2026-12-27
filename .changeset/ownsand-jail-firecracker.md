---
"ownsand-agent": minor
---

The privileged Linux agent now runs each Firecracker VM in a separate jail and refuses to launch without isolation. Run the service as root instead of granting capabilities to a non-root account. Use a static Firecracker binary and a state file system that permits execution, hard links and device nodes. Reserve UIDs and GIDs 2000000000 through 2000016383 for the agent and allow the service to create namespaces, change credentials and set up a chroot. Unprivileged local runs without Linux capabilities still use the agent account.
