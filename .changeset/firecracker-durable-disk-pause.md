---
"ownsand-agent": patch
"@servers/ownsand-api": patch
---

Keep the root file system frozen through Firecracker OUTBOUND pauses and disk-only captures. Reject captures without a confirmed durable pause. Publish the compatible Linux image before releasing this agent. On existing devices, follow the [image rollout and replacement procedure](https://github.com/delinoio/mono/blob/main/docs/cmds-ownsand-linux-image.md#image-rollout-for-firecracker-disk-snapshots) before updating the agent.

Classify the guest disk control RPCs as non-billable.
