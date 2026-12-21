# delino-gateway

## 0.2.0

### Minor Changes

- 7b90d16: Use the optional cloud commands to sign in with Logto, manage hosted inference and connect a Hybrid installation.
- 0b71724: Unify the self-hosted Delino Gateway web console with the Delino Suite shell, centered sign-in layout, design tokens, and Overview readiness indicator while preserving strict `style-src 'self'` CSP compatibility.

### Patch Changes

- 2da0cdd: Keep the Gateway console on the current page and tab after a reload. Use the browser's Back and Forward buttons to return to previous views.
- b8ed6b2: Prefill provider endpoints, key requirements and allowed API paths from the Gateway catalog. Show providers with setup defaults first and identify entries that require manual configuration.

## 0.1.1

### Patch Changes

- 7303441: Ship the self-hosted Gateway with its embedded console as Linux amd64 and arm64 archives on GitHub Releases and a multi-platform image on GHCR.
