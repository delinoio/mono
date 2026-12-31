# Repository Authentication Contract

## Scope

This contract defines user authentication and identity for every project and domain in the repository. Only the [self-hosted Gateway](project-delino-gateway.md) manages installation identities locally and accepts operator-configured OIDC. Its credentials grant no access to Delino accounts or hosted services. [DeliDev](apps-delidev-foundation.md#sign-in) and [Lino](apps-lino-desktop.md) use Logto authorization code with PKCE for native sign-in. All other project and domain contracts may add authorization rules, but they must not introduce a separate identity system. The credentials listed under [Documented exceptions](#documented-exceptions) are not an identity system for people.

## Identity provider

- [Logto](https://docs.logto.io/) is the only identity provider. All services share one Logto tenant per deployment environment, so a user signs in once and uses the same account across every service.
- Do not add service-local password storage, sign-up flows, session stores that replace Logto sessions, or another identity provider. Add social, enterprise or other sign-in methods as Logto connectors in the shared tenant.
- Register each user-facing app as a Logto application and each backend API as a Logto API resource in the shared tenant. Record the application type, API resource indicator and required scopes in the owning domain contract.
- The [`delino` command](cmds-delino-cli-foundation.md#sign-in) is one Logto native application for every hosted service. One device authorization names the API resource of each service, and each service gets its own access token.

## User identity

- The Logto user ID (the `sub` claim) is the canonical user identifier across all services. Store it as the foreign reference for user-owned data; do not derive user identity from email addresses, usernames or display names.
- Logto remains the source of truth for credentials and sign-in identities. [Delino Accounts](project-accounts.md) is the source of truth for the shared account profile and account settings.
- Services may keep service-specific preference records keyed by the Logto user ID. They must not copy the shared account profile into their own storage as a source of truth.

## Account management

Every service uses [Delino Accounts](project-accounts.md) for account management.

- User-facing profile and account settings live in the Delino Accounts web app at `https://accounts.delino.io`. Other services link to it. They must not build their own account management pages.
- Services read shared account data from the Delino Accounts API at `https://accounts.api.delino.io`. Record each consuming service in the [API server contract](servers-accounts-api-foundation.md) before it calls the API.
- Sign-in, sign-up and sign-in method management stay in Logto, according to the identity provider rules above.

## Native sign-in

DeliDev and Lino use the [native app authorization code flow](https://www.rfc-editor.org/rfc/rfc8252) in the system browser. Register the exact desktop and mobile redirect URIs in each native Logto application. Logto fixes the grant type at registration. Keep the separate device-flow clients for older releases. Mobile refresh tokens are scoped to the client ID, so users sign in once after the upgrade.

The Rust host generates a new random state and PKCE verifier for each attempt. It sends the S256 challenge, scopes and API resources to `/oidc/auth`. On desktop, bind to an available IPv4 loopback port only during sign-in. Logto allows a different port on the registered native loopback URI. Use the chosen port for both authorization and exchange. On mobile, the OS delivers the app-specific link to the running host. Accept one response at the registered URI with the matching state. Exchange the code at `/oidc/token` with the original redirect URI and verifier. Never pass the code, verifier or tokens to the webview.

Cancel, denial, a new attempt or a ten-minute callback timeout ends the wait. Discard late responses, including an exchange that completes after sign-out. If the app exits, start a new sign-in.

## Native mobile sessions

DeliDev and Lino share `crates/native-session/`. On iOS and Android, store only the latest Logto refresh token for the app, tenant and client ID. Use the app's private iOS Keychain or Android Keystore-backed encrypted storage. Never return tokens to the webview. When the app restarts, create a new local session ID and request fresh access tokens on demand. Keep the saved grant on temporary network failures. Clear it on sign-out, `invalid_grant` or an API authentication rejection for that session. Desktop sessions stay in memory.

## Browser sign-in sessions

The hosted apps use [delino-auth](packages-delino-auth-foundation.md) to start Logto sign-in on ordinary entry routes after session restoration finds no session. Callback pages, invitation handoffs and SandRun's GitHub setup keep their own recovery flows. Mock builds and builds without a Logto registration keep their existing entry screens.

Delino Accounts, Gateway Cloud, OwnSand, SandRun, SandCrew and SandFlow use the same Logto browser storage. The SDK falls back to the legacy sign-in session key when the current key for that application is absent. When the SDK consumes the sign-in session, it clears both keys for that application so revisiting the callback uses the app's idle route. Remove the browser SDK patch when the pinned SDK clears both keys or drops the legacy fallback.

SandFlow requests `sandflow:use` for `https://sandflow.api.delino.io`. Lino requests `lino:use` for `https://lino.api.delino.io`. Each product uses its own Logto application. Lino's Linux, iOS and Android clients share its macOS and Windows client ID but omit the additional computer setup scopes and resources. Their backends use the grants below for background work and never forward user access tokens to another API.

The [Lino mobile share page](servers-lino-api-foundation.md#mobile-sharing) uses a separate Logto single-page application. It signs in on demand with authorization code and PKCE and requests `lino:share` for the Lino API. The API requires the configured share client ID and this scope together. It returns only the signed-in subject from `GetHome` and only the saved ID from `SaveMemory`. All other procedures are denied, even if the token also has `lino:use`.

## Token validation

Backend services must validate every Logto access token before they trust it. Follow [Logto's access token validation guide](https://docs.logto.io/authorization/validate-access-tokens).

- Read the issuer and JWKS URI from the tenant's OpenID Connect discovery document (`<tenant endpoint>/oidc/.well-known/openid-configuration`), or configure the issuer `<tenant endpoint>/oidc` and JWKS URI `<tenant endpoint>/oidc/jwks`.
- Verify the signature with the tenant's JWKS keys, and verify the issuer and expiration.
- Accounts, OwnSand and SandRun require a JSON `keys` array when they refresh the JWKS cache. A missing or null `keys` member preserves the cached keys and the last successful fetch time. The refresh attempt still starts the cooldown. An empty array replaces the cache with an empty key set and updates the successful fetch time. An HTTP JWKS response larger than 1 MiB fails the refresh with a fixed error before parsing, so it also preserves the cached keys and the last successful fetch time and starts the cooldown; a response of exactly 1 MiB is accepted. A failed fetch logs `logto_jwks_fetch_failed` with a `kind` classification (`timeout`, `canceled`, `dial`, `tls`, `status`, `read`, `request`, `too_large`, `file` or `other`) and the HTTP `status` when the response has one. The record never contains the configured URL, its query values, the key set file path or the nested error text, and the returned error and the cache and cooldown behavior do not change.
- Verify that the `aud` claim matches the service's own API resource indicator. For organization permissions without an API resource, `aud` is `urn:logto:organization:<id>`.
- Split the space-separated `scope` claim and check the scopes the operation requires.
- For organization-level API resources, check that the `organization_id` claim matches the organization in the request.
- Do not accept ID tokens as API credentials.

## Service-to-service calls

The [shared organization API](protos-accounts-api-contract.md#shared-organizations) separates `accounts:organizations` (users) from `accounts:product-access` (machines). Only product clients mapped by Accounts may check their own product's grants and report first use. Use the verified subject, not a user ID supplied by an untrusted client. This access does not authorize calls to another product or to billing operations.

- A backend service that calls another Delino API server-to-server uses a Logto machine-to-machine access token (the client credentials grant of its own machine-to-machine application in the shared tenant). The token's audience is the target API resource, and it carries the scope that the target operation requires. It is a Logto access token, so it needs no [documented exception](#documented-exceptions).
- The target validates it like every access token. Logto client credentials tokens carry the application ID as `sub`, equal to `client_id`. A target that has operations only for services accepts only such machine-to-machine tokens there, and rejects machine-to-machine tokens on operations for users, except under the on-behalf-of rule below.
- The target trusts the machine credential and its scope, not an end user. A calling service checks its own authorization of the user before it calls on the user's behalf, except for a read-only lookup of the user's own membership that its contract records and that the check itself needs.
- On-behalf-of rule: a target may accept a machine-to-machine token on an operation for users only when its contract records an on-behalf-of scope for that operation and the table below lists it. The calling service names the acting user's Logto user ID in the request header `Delino-Acting-User`. The target rejects the header with every other credential, authorizes the acting user exactly as if the user called (membership, role, ownership and per-user limits), and records the acting user and the calling service (the `client_id`) in its audit events and logs. The calling service sends the header only for a user that it authenticated with a Logto access token or a documented personal key authorized for delegation for the request it serves, or for background work on data that this user owns in the calling service, including the cleanup of that data.
- Record each machine-to-machine scope in the contract of the target API server, and each consuming service in that contract before it calls the API. Recorded scopes:

| API resource                     | Scope                                            | Operations                                                                                                                                             | Consuming services             | Owning contract                                                                      |
| -------------------------------- | ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------ | ------------------------------------------------------------------------------------ |
| `https://accounts.api.delino.io` | `accounts:report-usage`                          | `UsageService`: usage reports, billing statuses, organization links and organization billing reads                                                     | `ownsand-api`                  | [API server contract](servers-accounts-api-foundation.md#authentication)             |
| `https://ownsand.api.delino.io`  | `ownsand:run-sandboxes`                          | Same-organization device and template discovery, managed sandbox lifecycle and relay operations                                                        | `sandrun-api`                  | [Managed sandboxes](servers-ownsand-api-foundation.md#managed-sandboxes)             |
| `https://ownsand.api.delino.io`  | `ownsand:act-for-user` (on-behalf-of)            | Organization and device list/get, sandbox, warm pool, snapshot, data path and relay RPCs for the user in `Delino-Acting-User`                          | `sandcrew-api`, `sandflow-api` | [OwnSand delegation](servers-ownsand-api-foundation.md#delegated-authentication)     |
| `https://sandrun.api.delino.io`  | `sandrun:act-for-user` (on-behalf-of)            | Every `DevSessionService` RPC, `OrganizationService.ListOrganizations` and `OrganizationService.GetOrganization`, for the user in `Delino-Acting-User` | `sandcrew-api`, `sandflow-api` | [Control plane contract](servers-sandrun-api-foundation.md#delegated-authentication) |
| `https://sandcrew.api.delino.io` | `sandcrew:act-for-user` (on-behalf-of)           | `SessionService` calls to create, get, pause, delete, send a message and list events for the service’s own sessions                                    | `sandflow-api`                 | [SandCrew delegation](servers-sandcrew-api-foundation.md#delegated-authentication)   |
| `https://sandcrew.api.delino.io` | `sandcrew:act-for-user-read-only` (on-behalf-of) | `SessionService` calls to create, get, list events and delete the service’s own read-only sessions                                                     | `lino-api`                     | [SandCrew delegation](servers-sandcrew-api-foundation.md#delegated-authentication)   |

- Machine-to-machine client secrets are secrets and follow the [environment contract](repository-environment-contract.md).

## Documented exceptions

A project may accept a credential other than a Logto access token only when its project index records the exception, its scope and its controls, and this section lists it. An exception never adds an identity provider, a password store or a sign-in flow for people.

| Project                                                   | Credential                                                                                                                              | Scope                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     | Owning contract                                                           |
| --------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| [Delino Accounts](project-accounts.md)                    | Signed Paddle webhook deliveries (the `Paddle-Signature` HMAC with the Paddle notification destination secret)                          | A valid signature authenticates only the delivery of a Paddle event to `POST /webhooks/paddle` of `accounts-api`. It gives no access to any RPC. Deliveries with a missing or invalid signature, or with a timestamp more than 5 minutes off, change nothing, and a repeated Paddle event ID is ignored.                                                                                                                                                                                                                                                  | [Cross-Domain Invariants](project-accounts.md#cross-domain-invariants)    |
| [`delino-gateway-cloud`](project-delino-gateway-cloud.md) | Virtual keys, service tokens and Hybrid installation credentials issued after Logto authentication                                      | A virtual key allows inference in the issuing workspace only. A service token allows only `ManagementService/Execute` with the permissions that its Logto owner selected for one of the owner's teams or workspaces, and it cannot manage identities or Hybrid installations. Store digests, recheck owner and policy at dispatch, and support revocation and expiration. Hybrid tokens allow policy fetch and signed status and usage delivery for one installation. Store only token digests, encrypt signing keys and support rotation and revocation. | [Gateway Cloud](project-delino-gateway-cloud.md#cross-domain-invariants)  |
| [`ownsand`](project-ownsand.md)                           | Organization and membership-bound personal API keys for programs, and one-time enrollment tokens and device key pairs for device agents | API keys have a subset of the `member` permissions of one organization; an enrollment token expires within 24 hours and creates exactly one device in one organization; device credentials reach only their own device's agent channel and relay connection. The server stores only hashes of API keys, enrollment tokens and device session credentials. Relay RPCs use these credentials or Logto access tokens and add no credential of their own.                                                                                                     | [Identity and access](project-ownsand.md#identity-and-access)             |
| [`sandrun`](project-sandrun.md)                           | Personal API keys for programs such as coding agents, and signed webhook deliveries from GitHub (the SandRun GitHub App webhook secret) | A personal API key authenticates as its user in one organization and only on `DevSessionService` RPCs; it has an optional expiry and is revoked when the user leaves the organization. The server stores only hashes of API keys. A valid webhook signature authenticates only the delivery of an event from that sender to its webhook endpoint. It gives no access to any RPC. Deliveries with a missing or invalid signature create nothing.                                                                                                           | [Identity and access](project-sandrun.md#identity-and-access)             |
| [`sandcrew`](project-sandcrew.md)                         | Personal `sandcrew_` bearer keys issued to Logto users                                                                                  | One organization and membership, session RPCs and selected metadata reads only. The server stores SHA-256 digests, checks live grants, supports expiration and revocation and invalidates keys on departure. SandCrew may name the verified key owner on downstream delegated execution calls.                                                                                                                                                                                                                                                            | [Personal API keys](servers-sandcrew-api-foundation.md#personal-api-keys) |
| [`sandflow`](project-sandflow.md)                         | Personal `sandflow_` bearer keys issued to Logto users                                                                                  | WorkflowService only, scoped to one organization and membership. Store only a SHA-256 digest, check live grants, support expiry and revocation and invalidate on departure. SandFlow can delegate as the verified key owner to OwnSand, SandRun and SandCrew.                                                                                                                                                                                                                                                                                             | [Personal API keys](servers-sandflow-api-foundation.md#personal-api-keys) |

## Configuration and secrets

- The Logto tenant endpoint, application IDs and API resource indicators are configuration. Application secrets and Management API credentials are secrets and follow the [environment contract](repository-environment-contract.md).
- Service-local `.env.example` files may list the names of Logto settings with placeholders only.

## Logging

Log authentication results with structured fields such as the Logto user ID, the API resource and the rejection reason. Never log access tokens, refresh tokens, ID tokens, authorization codes or application secrets.

The shared Go machine token client and the SandFlow worker emit one `logto_machine_token_failed` warning for each failed Logto client credentials fetch. Each warning records the configured API `resource`, `scope` and failure `kind`: `request`, `timeout`, `transport`, `status`, `decode` or `invalid_grant`. The warning includes the HTTP `status` only for a status failure. Omit the token endpoint, client ID, credentials, response body and raw errors. Successful fetches and cache hits emit no warning. Callers that share a fetch share its warning.

## References

- [Logto documentation](https://docs.logto.io/)
- [Validate access tokens](https://docs.logto.io/authorization/validate-access-tokens)
- [Environment contract](repository-environment-contract.md)
- [Delino Accounts project index](project-accounts.md)
