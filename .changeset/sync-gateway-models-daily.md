---
"@apps/delino-gateway": minor
"@delino/gateway-protos": minor
"@servers/gateway-api": minor
"delino-gateway": minor
---

Add prices, limits and capabilities from models.dev to curated providers every day, and refresh each provider's own model index automatically. A price that drops to zero or changes by more than a factor of 4 waits for a decision in `model.review` and `model.resolve`. Set `MODELS_DEV_URL` to a mirror or to `off` to stop the download.
