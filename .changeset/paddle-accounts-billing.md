---
"@servers/accounts-api": patch
"@delino/accounts-protos": patch
---

Use Paddle for subscriptions, credit purchases and invoices. Defer automatic top-ups when Paddle locks a subscription for renewal. Before deployment, follow the Paddle settings and cutover steps in the Accounts API contract. Deploy the Accounts web checkout with the server. Each billing account needs a new Paddle subscription.
