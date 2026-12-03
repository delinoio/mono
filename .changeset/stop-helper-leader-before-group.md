---
"ownsand-agent": patch
---

Stop only the guest helper process first when the process runtime pauses or deletes a sandbox on Linux, and the rest of its process group after the helper stops. A group-wide stop could stop a child that the helper had started but not yet executed and leave the helper blocked, so Pause and Delete failed after 5 seconds with "helper did not stop".
