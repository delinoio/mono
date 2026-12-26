---
"@servers/accounts-api": minor
---

Replace Paddle with Polar as the payment provider. Before the deployment, configure the Polar organization as the server contract describes and set `POLAR_ENVIRONMENT`, `POLAR_ACCESS_TOKEN`, `POLAR_WEBHOOK_SECRET`, `POLAR_SUBSCRIPTION_PRODUCT_ID` and `POLAR_TOP_UP_PRODUCT_ID`. The server does not start without them and no longer reads the `PADDLE_*` settings. The migration ends all Paddle subscriptions and keeps the credit, so start a new subscription for each billing account. Top-ups can now ask the customer to authenticate the payment, and stop while a payment is disputed.
