---
"ownsand-agent": patch
---

Keep the Linux image and kernel builder bind mounts pointed at the resolved host directory when a cache or output path ends in whitespace or contains a carriage return. Docker trims or rewrites such a `--mount` source, so the builders now mount it through a symbolic link in the build stage, and exit before they create a container when the stage path itself cannot be named that way.
