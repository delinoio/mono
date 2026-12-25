---
"@apps/delino-accounts": patch
---

Validate the Paddle client-side token format during the build: `PUBLIC_PADDLE_CLIENT_TOKEN` must be `test_` (sandbox) or `live_` (production) followed by 27 ASCII letters or digits.
