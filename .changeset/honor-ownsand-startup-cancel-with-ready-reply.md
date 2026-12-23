---
"ownsand-agent": patch
---

Reject a guest supervisor reply that is ready after the create context ended. Create now returns the cancellation error and the background cleanup reaps the supervisor, instead of accepting the helper PID and running synchronous failed-start cleanup.
