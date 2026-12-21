# @apps/delino-gateway

## 0.1.2

### Patch Changes

- 2da0cdd: Keep the Gateway console on the current page and tab after a reload. Use the browser's Back and Forward buttons to return to previous views.
- b8ed6b2: Prefill provider endpoints, key requirements and allowed API paths from the Gateway catalog. Show providers with setup defaults first and identify entries that require manual configuration.

## 0.1.1

### Patch Changes

- a201758: Build the React and TypeScript Gateway console with Rsbuild for local development and Linux release archives. Source builds need the console build and the `gateway_console` Go tag to include the web UI.
