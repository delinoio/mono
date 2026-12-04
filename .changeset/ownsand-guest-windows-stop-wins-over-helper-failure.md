---
"ownsand-agent": patch
---

The Windows `ownsand-guest` service now reports a normal stop when a stop or shutdown request is pending at the moment the helper ends with a failure. Before, the failure could win, and the service-specific exit code made the Service Control Manager restart a service that was stopped on purpose. A helper failure with no pending stop request keeps its service-specific exit code.
