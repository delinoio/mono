# @delino/gateway-protos

## 0.2.0

### Minor Changes

- abc556b: Add prices, limits and capabilities from models.dev to curated providers every day, and refresh each provider's own model index automatically. A price that drops to zero or changes by more than a factor of 4 waits for a decision in `model.review` and `model.resolve`. Set `MODELS_DEV_URL` to a mirror or to `off` to stop the download.

## 0.1.0

### Minor Changes

- 56feb4f: Manage customer installations, publish versioned policies and receive signed Hybrid usage and status events.

## 0.0.1

### Patch Changes

- ee5deff: Add TypeScript bindings for the Gateway v1 management and Hybrid services.
