---
"@servers/accounts-api": patch
---

Log `billing_paddle_cancel_unconfirmed` when Paddle answers an immediate subscription cancellation with a success status but no decodable subscription, instead of `billing_paddle_call_failed`.
