# Delino Gateway Web console

## Scope

The web console lives in `apps/gateway/`.

## Runtime and Language

The private workspace package `@apps/gateway` uses React and strict TypeScript. Rsbuild compiles the entry point in `src/main.tsx` with the React plugin. The Go handler serves the document at `/`, the JavaScript bundle, stylesheet, SVG icon and runtime license notices under `/console/`, and one text catalog for each language besides English under `/console/messages/`. The executable requires no external asset host, Pages deployment or Node.js runtime.

The console deviates from the [repository default](repository-defaults.md) of React Query with `@connectrpc/connect-query` for frontend server state. It does not depend on either package. Its server state is held in React state and loaded with `fetch` requests to `ManagementService/Execute`. The [Gateway protocol contract](protos-delino-gateway-contract.md) keeps JSON as the encoding.

The development and distribution builds use the `gateway_console` build tag. Missing generated assets must fail compilation. A Go-only build without that tag provides the CLI and API and returns an installation notice with HTTP 503 at `/`. Never serve directory listings, source maps or package metadata.

## Users and Operators

Workspace operators using keyboard, screen reader, desktop or mobile.

## Interfaces and Contracts

The standalone entry runs the [in-app browser script](packages-delino-ui-foundation.md#in-app-browsers) before mounting the console. It preserves hashbang routes. The embedded pages leave this step to their host.

Use same-origin Connect requests unless a [host](#hosted-use) embeds the console. Show effective grants, decisions, usage and permitted next actions. Show a virtual key with an explicit empty model or provider list as granting nothing, distinct from a key that omits its lists and inherits the enclosing scope. On Policies, the **Access & routing rules** card follows the same rule in the workspace and virtual key scopes: an empty effective model or provider list grants nothing, and only a missing list shows that there is no restriction. In the virtual key scope, a selected key shows only its own policy: while it loads or after it fails, Policies shows the loading state or the error and no limits, rules, guardrails, queue settings or active badge. Only an empty selection shows the workspace policy. Preserve request IDs on failures. When the gateway locates an input problem, or explains a denial or a name conflict, show its fixed message and field in the existing error text, and never the untyped message of the response. Without an explanation, a denial asks the person to contact a workspace owner. Distinguish empty, loading, stale, denied and failed states. On Requests and Agent runs, the detail panel shows only the latest selection: ignore a reply for an earlier selection, and fetch the selected record again when the page data refreshes, keeping the shown detail until the reply arrives. Apply Toss guidance and WCAG 2.2 AA. Match the unified Delino Suite visual shell (sticky top bar with `Delino / Gateway` and `Self-hosted` lockup, centered 2-column canvas with a 240 px floating grouped sidebar on desktop and a modal slide-in navigation drawer on compact viewports of 900 px or less, and centered sign-in card) using static self-hosted CSS compatible with `style-src 'self'`, scoped to Gateway shells so base element styles do not leak into a host page, and without hosted `AppSwitcher` links. On Health, the Active incidents tile counts every open incident. Its caption names a service with an open incident, a degraded service first and otherwise a stale one, and reads `All clear` only when no incident is open. On Health, each Budget alerts row shows the alert kind and time. A row names the recorded `ScopeID` when the alert carries one, and shows the budget period with the used and budget amounts when the alert carries a period. Only `threshold` alerts show a threshold percentage. Never attribute an alert to a scope that it does not carry. A Health sub-tab shows only the error of its own load, and its loading state until that load settles. Budget alerts and Audit log state that no entries exist only after a successful empty reply of their own load, not while it is pending or after it fails. On Health, state that no alert rules, webhook deliveries or held deliveries exist only for a current `monitor.get` reply. While it loads or after it fails, say so instead. A failed reload keeps the rows of the earlier reply.

The invitation and password recovery forms on the sign-in card accept a new password of 12 to 1024 UTF-8 bytes, which is the [gateway rule](servers-delino-gateway-contract.md#security). Their hint and placeholder name bytes. For another length, show the rule as the form error, keep the typed values and send no request. Do not use the `minlength` attribute for this rule, because it counts UTF-16 code units. Password sign-in applies no length rule.

Use hashbang routes for console pages and tabs, such as `#!/provider-keys` and `#!/requests/playground`. Restore the view after sign-in, reload, and browser Back or Forward navigation. An empty or unknown page opens Overview. An unknown or unavailable tab opens the first visible tab. Page tab lists use manual activation: Left and Right Arrow move focus between tabs and wrap, Home and End move to the first and last tab, Enter or Space selects the focused tab, and Tab leaves the list. Every tab controls the tab panel, which shows the content of the selected tab. Keep form input, record identifiers and credentials out of routes.

On Overview, the Workspace health card reports that all models are healthy only when every `status.get` row is `healthy`. A `degraded` row shows the degraded and healthy counts. Without a degraded row, a `stale` or `unknown` row shows the stale, unknown and healthy counts in a non-success tone: warning when any row is stale, otherwise neutral. An empty result shows that no probe data exists yet.

A failed Overview request never reads as incomplete setup. A setup step with an earlier result of the same workspace keeps it and says that it was not refreshed. A step without one shows an unknown status, and the readiness badge counts the unknown steps. The setup card warns until every check succeeds. When `status.get` fails, the Workspace health card says so. It marks an earlier result as the last known one, without a success tone, or shows an unknown health status.

Every team starts with a workspace named `Default`, so a workspace name does not identify a workspace. In the workspace picker, a workspace whose name another workspace has also names its team, and then its ID if the team does not tell them apart. Under **Workspaces** on Access, every row names its team. A team whose name another team has also names its organization. A team that `identity.list` does not return shows its ID.

Keep Access available without a workspace. Use the signed-in account and current organization and team grants from `identity.list` for personal and scope actions. After a successful `session.revoke` from Access, remove that session from **Active sessions** without a manual refresh. A failed revoke leaves the list unchanged.

On Policies, the **Effective limits** card shows the token cap and the request cap separately, in both the workspace and the virtual key scope. Each cap shows the smallest positive value of the returned `Limits` layers with its unit, or `Unlimited`.

On Policies, the virtual key scope shows only the reply for the selected key. A new selection removes the policy of the previous key, and a late reply or error for an earlier selection changes nothing.

On Policies, the guardrail card shows the guard settings of each `Inherited` entry and of `Direct` in the `policy.get` response. Show each layer separately, because allowlists of different layers intersect. Show each content rule's ID and action and every tool list entry. Show an empty allowlist as a denial of all tool calls. Show the empty state only when no layer sets a rule or restricts tools. Never render guard rule patterns on this page, including its raw JSON view, because a pattern can contain the text that it matches.

On Providers, **Use preset** opens an editable draft with the canonical ID as its name, the API base URL, the provider key requirement and allowed API paths from `catalog.search`. For manual entries, prefill only the name. Leave self-hosted status to the operator and register credentials separately. Selecting an entry must never save it. State that no preset matches only after a successful empty `catalog.search` reply, not while a search is pending or after it fails.

On Provider keys, a key with an active `CooldownUntil` shows `Cooldown` and the reason from `Block`. Otherwise a key whose latest attempt failed (`Verified` is false and `LastAttempt` is set) shows `Error`. An owned account with neither state and the `AccountStatus` `reconnect_needed` shows `Reconnect needed`, as on Accounts. Every other key shows `Active`, also one without an attempt. **Active credentials** counts only the `Active` keys. **All providers** is a choice of its own, so the filter can also select a provider that is named `all`. When the provider filter selects a provider that no longer has a key, for example after a revoke, the filter returns to **All providers**. In **Quota and cooldown**, a remaining request or token counter of zero shows `0`, because it means exhausted. A missing counter shows no part for it.

On Accounts, show the pools and accounts of `account.usage`:

- The cards cover only the accounts of the signed-in person, which are the accounts with `Details`. **Available accounts** counts `active` and `unknown`, and its caption counts the others by status. **Next reset** is the soonest end of a wait or reset of a window with allowance. **Used vs. paid** compares only accounts with a known fee and list value, and its caption counts the others.
- Each pool has a card with one row for each account. Accounts without a pool have their own card. For the account of another person, show the status and no plan, use or idle time.
- A bar shows the used part of a plan window. The text gives the remaining percentage and the reset. Mark an estimate with `Estimated` and `~`. A window without a known use has no bar. Show 0% only when nothing remains.
- `provider.list` and `catalog.search` supply the name of the service, and `pool.list` the order of the accounts and the reason for a reconnection. If one of them fails, keep the page and report it.
- **Connect account** offers the catalog services with the kind `subscription` and a `KeyURL`, and links that page. It requires the statement that the account is the person's own. Keep the key only in its password input, and clear the input on each submission. Send the renewal date as the start of the selected day in UTC, and show a renewal as its UTC day, because the gateway counts billing cycles in UTC. **Reconnect** calls `account.connect` for the same account. For a provider without a catalog service, it opens the provider key form. That form and **Rotate** on Provider keys also require the statement for an account of the person, because the gateway needs a new one after a password recovery.
- **Edit pool** reads the pool again before it opens, because `pool.set` replaces the complete pool. If the person leaves the page, changes the workspace or opens another form before the answer, do not open it. Send the `Models` of the pool, which the form does not show. Only the owner can edit a pool.

On Models, **Price changes to review** lists the open proposals of `model.review` above the catalog and appears only when there is one. Show each further rate that the proposal changes, such as a cache or tier rate. A decision sends the proposal that the row shows. If another proposal replaced it, load the reviews again and ask again.

On the Models Catalog, **All providers** is a choice of its own, so the provider filter can also select a provider that is named `all`. The accessible names of the comparison checkbox, **Edit** and **Inspect** of a row name the model and its provider, because several providers can serve one model ID. The header checkbox selects or clears only the rows that the provider and text filters show, and it is checked only when at least one row is shown and all shown rows are selected. Selections on hidden rows stay in the selected count and in the comparison. **Clear** removes every selection. **Edit** fills the saved retirement date and time in the local time zone, to the minute. Saving another field keeps the stored retirement, and emptying the input clears it.

On **Upcoming retirements**, the rows, the loading state and the error belong to the selected retirement window and to the provider filter of the Catalog tab. Read the list again on each visit to the tab and after the page data refreshes, so that it agrees with the count, and name the provider while the filter limits the list. A retirement is upcoming only while its time is later than now. The list, its tab badge and the catalog warning leave out past retirements, which `model.list` and `model.retirements` also return. Keep the loading state until the request for the selection settles, and ignore a reply or failure for an earlier selection.

On **Sync status**, request `model.status` for each catalog provider without a status, including a provider that a workspace refresh adds while the tab is open. A row shows the loading caption only while a request for its provider is pending.

On Configuration, **Declarative workspace YAML** shows every key that `config.get` returns, because `config.preview` and `config.apply` treat the submitted YAML as the complete next configuration. Copy YAML and Preview changes use exactly the shown text, so previewing it without edits reports no changes. Quote every string that YAML could read as another value. Mask only string values under secret-like keys, so that alias, provider and priority names survive. The **Timeouts & Probes** card shows `Health.KeyCooldown`, which `config.get` returns in nanoseconds, in seconds. The shown YAML keeps the nanosecond value. **Revision history** loads `config.history` when its tab first opens and again after the page data refreshes, so that a confirmed apply or rollback appears without leaving the page. It keeps the shown list until the reply arrives and ignores a superseded reply.

On Configuration, **Revisions & Rollback** shows in **Actor** the [recorded applier](servers-delino-gateway-contract.md#security) of each revision that `config.history` returns, and `—` for a revision without one.

On Aliases, the route chain of an alias without a positive `Weight` lists its routes by `Priority`, then `KeyPriority`, then listed order, and labels the first one `Primary`. This is the order of the gateway before model rules, session affinity, strategy metrics, quota and eligibility checks. An alias with a positive `Weight` keeps its listed order, because weighted selection has no fixed order.

`alias.set` replaces the whole alias. When the operator edits an alias, send its stored settings that the form does not show, including `LocalOnly`, `Strategy`, `Rules` and the other route fields. Route settings move with their route. Turning on the free flag removes the hidden nonzero price overrides of that route. Do not submit an edit that leaves a routing rule without a route for its model. A route names a provider or an account pool. The form for a pool route hides the provider key and drops the stored fields that such a route cannot have. The alias list shows the name of the pool in place of the provider.

`policy.set` replaces the whole stored policy. **Replace policy** reads the policy of the selected scope with `policy.get` and fills its inputs from it: `Direct` for a virtual key, and the first `Inherited` entry for the workspace. At submission it reads the policy again and applies only the inputs that the operator changed, so every other stored field keeps its value, including `Priorities`, `TrustedCustomer` and the access fields that the form does not show. Clearing a changed input removes that limit or access list, and an untouched empty list stays empty. The form never shows stored guard rules, because a pattern can contain the text that it matches: an empty guard input keeps them, and a value replaces them. For JSON that the form cannot read, it shows its catalog text, not the message of the browser, and sends nothing. The form cannot submit while the policy loads or after the read fails.

On Policies, the **Queue & priority** card shows the queue depth (`Queue.Depth`) and the maximum wait (`Queue.MaxWaitSeconds`) that `policy.get` returns, in both the workspace and the virtual key scope. A zero or missing value shows `Default`.

On Virtual keys, a `key.list` rotation with the status `scheduled` or `unconfirmed` is pending. Count it in **Scheduled rotations**, use the earliest such instant for **Next:**, whatever its UTC offset or fraction width, and show `Scheduled · <time>` in its row unless the key is revoked.

On Usage, group the breakdown by the selected **Group by** dimension. Before **Apply**, group the loaded records by their value for that dimension and put records without a value under `unknown`. After **Apply**, show the groups of its `usage.get` reply only for the dimension of that request. After the operator selects another dimension, group the records that **Apply** returned until the next **Apply**. A page refresh after **Apply** keeps the records that it returned on the **Records** tab and in the counts, and shows the reloaded version of each of them, for example after **Settle**. The table title, key column and counts name the same dimension. The **Requests** caption counts the loaded records with the basis `estimated` or `unknown` as estimated or unsettled, and reads `All settled` only without such a record.

Send `CreateOnly: true` on both provider creation forms. The gateway checks the name in the configuration transaction so a partial form cannot replace an existing provider.

On Agent runs, the trace of the selected run lists every tool call that `run.get` returns in `Tools`. Show the tool name, outcome, duration, time, request link and the run that reported the call. Show the rule of a call that has one and use the danger style for a blocked call. Never show tool arguments or results. A trace without tool calls has no tool section.

Keep the navigation and forms in sync with every v1 management action. Offer Hybrid controls to the installation owner on Access. On the Hybrid tab, list every held delivery that `hybrid.status` names in `HeldIDs`, each with its own retry control; `Held` is only their count. Require both workspace management and credential management for restore and rollback. Keep confirmations bound to the exact preview input. Head the result of a confirmed apply, rollback or restore **Result**, so that it does not read as a preview. Show model comparisons and Playground results side by side. A new shadow comparison removes the earlier report, so that a failed comparison, such as one with an end before its start, shows only its error. When a Playground result has a status other than 200, mark its card as failed and show the status and code.

### Hosted use

The host can supply an organization ID for the `Delino-Organization-Id` header and a callback to close the view after a directory failure. A local installation never sends this header.

A hosted service can embed the workspace pages from the package entry `./embed` with the stylesheet `./console.css`. It calls `setHost` once before the first render. The host supplies the API origin, a source of access tokens, the permitted management actions, the account settings URL and the Installations page. The [Gateway Cloud API](servers-gateway-api-contract.md) owns the permitted actions. They must include `identity.list` and `usage.get`, which every session needs. The host owns sign-in, sign-out and the recovery screen after an ended session.

With a host, the console sends each request to the host's origin with only a bearer token. It sends no cookie and no console session header. It offers a page only if the host permits every action that the page and its tabs need. It hides each other button, tab and form input whose action the host does not permit. It never requests such an action. An unavailable page in a route opens Overview. No page links to an unavailable page, and Overview lists only the setup steps that have an available page. The provider form always requires a provider key and has no self-hosted option. The provider key form accepts a secret but no reference. When rendered without an `organizationId`, the standalone hosted top bar shows `Cloud`, a link to the account settings and a compact-viewport button that opens the grouped navigation drawer; the directory of a hosted user holds no name or email address, so the top bar shows no user.

When the host supplies an `organizationId` (embedded mode), the console omits its sticky top bar and renders a non-sticky workspace utility strip with the workspace picker, status indicator and refresh control. On compact viewports (900 px or less), the embedded console replaces the sidebar with a modal slide-in navigation drawer, bridges drawer registration, toggling and open state through the `delino:mobile-nav-register`, `delino:mobile-nav-toggle`, `delino:mobile-nav-state` and `delino:mobile-nav-host-ready` window events, and keeps a local navigation trigger in the utility strip until the host signals readiness through `delino:mobile-nav-host-ready` or cancels `delino:mobile-nav-register`. After that, the host trigger is the only navigation trigger, and closing the drawer without a page change returns focus to the control that had it when the drawer opened.

The self-hosted build sets no host. Its pages and same-origin requests stay as this contract describes them.

## Localization

The console follows the [localization contract](repository-localization-contract.md#react-apps) for the languages, the selection and the translation workflow. The language menu is in the top bar, also on the sign-in card. It lists each language by its native name. If a catalog cannot load, the current language stays and the menu names the language that failed. A message that is already on the screen, such as the reason of a failed request, stays in its language until the next action.

Keep every user-visible text of the console in the source catalog `i18n/messages/en.json`, not in components. `src/i18n.ts` returns the texts. Page names in routes, `Page` values, action names, field names, permissions, roles and values from the gateway are identifiers. They stay in English. Text that the gateway returns is shown as received. Format numbers, dates and amounts with `Intl` for the selected language. Amounts stay in US dollars.

A [host](#hosted-use) wraps the pages in `ConsoleLanguage` with its own language state, whose catalogs include the catalogs of the console. Without it, the pages are in English and show no language menu.

## Storage

The browser keeps the selected language under the `localStorage` keys of the localization contract. For local password login, store only the session ID in the tab's session storage. The browser sends the matching HttpOnly cookie to the management endpoint. On reload or history restoration, fetch the current directory and permissions with `identity.list`. Clear the ID on sign-out, self-revocation or authentication failure. An `unauthenticated` answer to any management request of the signed-in session counts as an authentication failure, whether the page loader, a dialog or a page tab sent it, also when the request shows no error. Clear the ID and return to the sign-in form with the sanitized message. Ignore the answer to a request of an earlier session. A failed sign-in request keeps the form and its own error. If tab storage is unavailable, keep the ID in memory for the current page. This includes history restoration: `pagehide` clears the page but keeps the ID of a local password session in memory, and a persisted `pageshow` restores it when tab storage returns none, so that the `identity.list` fetch and the workspace follow as with stored IDs. Sign-out, self-revocation and authentication failure leave no ID in memory. A session that holds a bearer token stays memory-only and does not survive `pagehide`.

The console keeps the ID of the selected workspace in the state of the current history entry, not in the route or in tab storage, so that a reload and Back or Forward navigation keep the workspace, also with a [host](#hosted-use). The last selection applies to each entry that the person visits in the same document. A selection never moves to another workspace without the person: if `identity.list` no longer returns the selected workspace, the picker shows no selection, a page that needs a workspace asks for one, and the console sends no workspace request until the person selects one. Without a selection in the history entry, the console selects the workspace of the sign-in reply, otherwise the first listed one. Sign-out clears the ID of the current entry.

Keep bearer tokens and temporary secrets in memory only. Never cache authenticated responses.

## Security

Render untrusted fields as text. Mask credentials except at one-time issuance. Do not include credentials in URLs.

A field name that ends in `token` does not make every value under it a credential. In raw JSON views, mask only text and lists under such a name. Show numbers, such as the route setting `BytesPerToken`. Show the fields of an object, such as a provider or alias with the name `my-token`, and apply the same rules to those fields.

## Logging

Display sanitized errors. Omit request payloads and key material from telemetry.

## Build and Test

Run `pnpm exec turbo run build lint typecheck test --filter=@apps/gateway` and `pnpm test` from the root. The `test` script runs `delino-i18n check` and Rstest. The tests check the operation definitions against the management schema and exercise React flows with Testing Library in Happy DOM. The Gateway workspace test builds the console first and checks the bundled handler. Run `go test ./apps/gateway` for the API-only build. Check focus, Escape, keyboard and screen reader behavior.

For live edits, run `PORTLESS=0 pnpm dev` with the [Gateway settings](servers-delino-gateway-contract.md#build-and-test) and the default development address. Open `http://127.0.0.1:13801`. The Rsbuild development and preview servers proxy the management call to `http://127.0.0.1:13800`. To run just the frontend against that listener, use `pnpm --filter @apps/gateway dev` or, after a build, `pnpm --filter @apps/gateway preview`.

## Dependencies and Integrations

React, React DOM, `delino-i18n`, TypeScript, Rsbuild, Go embed and the management protocol. The console does not use React Query or `@connectrpc/connect-query`; it calls `ManagementService/Execute` with `fetch` (see Runtime and Language).

## Change Triggers

Update this contract and affected consumers when interfaces, persistence or permissions change. Update the project index for ownership changes.

## References

[Project](project-delino-gateway.md) · [Defaults](repository-defaults.md) · [Workflow](repository-workflow-contract.md)
