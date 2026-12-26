---
'ownsand-agent': patch
---

The Linux guest helper now accepts vsock connections only from the host. It closes guest-local and unidentified connections before it serves them.
