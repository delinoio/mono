---
"ownsand-api": patch
---

Reject STUN URLs in `STUN_URLS` whose explicit port has a plus sign, so startup fails instead of advertising a URL with a non-RFC 3986 port.
