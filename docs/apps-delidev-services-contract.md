# apps-delidev services contract

## Scope

This contract owns AnyDash, the tool of [`delidev`](project-delidev.md) for the service connections: the screens and the Rust code in `apps/delidev/` that let people check and manage third-party cloud services, the encrypted vault and the settings sync. The vault, the connections, the shared HTTP client, the cached data and the sign-in with OAuth, the first scope of every service, the relay client, the registration of endpoints with the services and the settings sync with Google Drive are implemented. The screens of the feature are implemented. The rest of the feature is planned: the transfer with a QR code and the reception of pushes in the native host projects of iOS and Android. The [app foundation contract](apps-delidev-foundation.md) owns the app itself: its runtime, build, packaging and process logs.

## Runtime and Language

- Shell: the `delidev-shell` Rust crate. For this feature, it owns network requests to services, credentials, the vault, sync, the relay client and the work that a check request starts.
- Frontend: `delidev-frontend`. It never receives a stored credential.
- Targets: iOS, Android, macOS, Windows and Linux. Phone layouts are the primary design target of this feature.

## Users and Operators

- People who run small products or services and check them from a phone.
- Maintainers who register the OAuth clients and publish the app.

## Interfaces and Contracts

### Services

A user can add more than one connection for each service. A connection has a UUID v7 ID, a service ID, a display name and a credential.

| Service ID       | Connection                                           | First scope                                                          |
| ---------------- | ---------------------------------------------------- | -------------------------------------------------------------------- |
| `sentry`         | Region, and OAuth device authorization or auth token | List and read issues; resolve and ignore them                        |
| `glitchtip`      | Server URL and auth token                            | List and read issues; resolve and ignore them                        |
| `grafana`        | Server URL and service account token                 | List firing alerts; read dashboards; create silences                 |
| `cloudflare`     | OAuth with PKCE or API token                         | List zones and deployments; edit DNS records; purge the cache        |
| `posthog`        | Region or server URL and API key                     | Read saved insights and dashboards                                   |
| `supabase`       | Personal access token                                | List projects and their health                                       |
| `search_console` | Google sign-in                                       | Read search performance and sitemaps                                 |
| `firebase`       | Google sign-in                                       | List projects and apps; confirm other features against official APIs |

- Implement the services in this order: services that accept a token, then the Google services, because publication of the Google services depends on Google's verification of the app.
- Use documented public APIs only. Do not use browser cookies, private endpoints or credentials of another client.
- Request the narrowest scopes that the enabled features need. Request write access only when the user enables a feature that needs it.
- Do not request a restricted Google scope.
- Every action that changes or deletes data at a service asks for confirmation and names the affected resource.
- A failed connection shows its last successful data with the time and a specific failure. It does not block other connections.

### Commands

The frontend uses the feature only through Tauri commands. Names, fields, enum values and error codes are stable. A later version can add commands, optional fields, enum values and error codes, so the frontend must accept values that it does not know.

- Every command is asynchronous. Argument names and result fields use camelCase. Enum values use kebab-case, except for service IDs.
- IDs are strings with a UUID v7. Every field with the suffix `Ms` contains milliseconds since the Unix epoch or a duration in milliseconds.
- No result contains a credential.
- A failed command rejects with a `CommandError`. An argument that is absent or has the wrong JSON type or enum value rejects with a text from Tauri, because only a defect in the frontend can cause it.
- A command that changes or deletes data at a service takes the ID and the name of the affected resource, so that the frontend can name it in the confirmation.

| Command             | Arguments                                      | Result          | Purpose                                                   |
| ------------------- | ---------------------------------------------- | --------------- | --------------------------------------------------------- |
| `services_list`     | none                                           | `ServiceInfo[]` | List the services and their sign-in methods               |
| `vault_status`      | none                                           | `VaultState`    | Report whether the app can use the vault                  |
| `vault_reset`       | none                                           | none            | Move an unreadable vault file away and start an empty one |
| `connections_list`  | none                                           | `Connection[]`  | List the connections in the order of their creation       |
| `connection_create` | `input`: `NewConnection`                       | `Connection`    | Create a connection                                       |
| `connection_update` | `connectionId`, `changes`: `ConnectionChanges` | `Connection`    | Change a connection. An absent field stays unchanged      |
| `connection_delete` | `connectionId`                                 | `Connection`    | Delete a connection and return what was deleted           |
| `sign_in_start`     | `input`: `SignInInput`                         | `SignIn`        | Prepare a sign-in with OAuth                              |
| `sign_in_open`      | `signInId`                                     | none            | Open the page of the service in the system browser        |
| `sign_in_wait`      | `signInId`, `completedText`                    | `Connection`    | Wait for the user and store the connection                |
| `sign_in_cancel`    | `signInId`                                     | none            | End a sign-in. An unknown ID is not an error              |
| `link_open`         | `url`                                          | none            | Open a web page in the system browser                     |

- `sign_in_start` prepares a sign-in and opens nothing. The frontend then calls `sign_in_open` when the user continues, and `sign_in_wait` to get the result. A new sign-in cancels the previous one.
- The `input` of `sign_in_start` is `{ serviceId, displayName, server?, access, notifications? }` for a new connection or `{ connectionId, access, notifications? }` for a new sign-in of an existing one. `sentry` needs a `server` with a region, and the other services with a sign-in accept none. `access` is `read` or `read-write`. The app requests write access only when the frontend asks for it, so the first sign-in uses `read`. `notifications: true` also asks for the access that registers notifications, and only `sentry` supports it. The default is `false`. A new sign-in replaces the access of the old one, so the frontend repeats the values that the connection has.
- `SignIn`: `id`, `method`, `userCode` (or `null`) and `expiresAtMs`. When `userCode` is set, the frontend shows it, and the user compares it with the page of the service.
- `link_open` opens only an HTTP or HTTPS URL without user information and rejects other values with the field `resource`. The frontend uses it for the `webUrl` values of the results and for the documentation of a service. The webview itself never leaves the app.
- `completedText` is the translated text that the browser shows after the sign-in, with at most 200 characters. The Rust shell has no text of its own.
- `ServiceInfo`: `serviceId`, `server` (`none`, `region`, `url` or `region-or-url`) and `signInMethods`, a list of `{ method, available }` in the order in which the frontend offers them. `method` is `token`, `browser` or `device-authorization`. The frontend hides a method when `available` is `false`, because this build has no OAuth client for it or the platform does not support it.
- `VaultState`: `ready`, `damaged`, `key-missing`, `unsupported-version`, `secure-storage-unavailable` or `storage-failed`.
- `Connection`: `id`, `serviceId`, `displayName`, `server` (or `null`), `credentialState` (`stored` or `missing`), `signInMethod` (or `null`), `access` (`read`, `read-write` or `null` for a token), `notificationAccess` (`true`, `false` or `null` for a token), `credentialRevision` (or `null`), `createdAtMs` and `updatedAtMs`. A new credential does not change `updatedAtMs`. It changes `credentialRevision`, an opaque value, also when a sync brings it from another device. The frontend then forgets the service data of the old credential. When the credential is `missing`, the user must sign in on this device.
- `NewConnection`: `serviceId`, `displayName`, `server` and `credential`. `ConnectionChanges`: optional `displayName`, `server` and `credential`.
- `server` is `{ type: "region", region: "us" | "eu" }` or `{ type: "url", url, acceptInsecureHttp }`. The app rejects a URL with user information, a query or a fragment, and stores it with one trailing slash. An HTTP URL needs `acceptInsecureHttp: true`, which the frontend sends only after the user accepts the warning. The stored value is always `false` for an HTTPS URL.
- `credential` is `{ type: "token", token }`. The app removes surrounding white space. A token has at most 8 KiB of visible ASCII characters.
- A display name has 1 to 80 characters without control characters.
- A changed `server` needs a `credential` in the same request, so that no request can send the stored credential to another server.

#### Service data

- A command that reads from a service returns `ServiceData<T>`: `data` (or `null`), `fetchedAtMs` (or `null`) and `failure` (a `CommandError` or `null`). After a failed request, `data` contains the last successful data of the same arguments with its time, or `null` when there is none. The command itself rejects only when the vault, the connection or an argument is not usable.
- A command that changes a service returns its result directly and rejects on every failure. It does not change cached data, so the frontend reads the data again. Before the change, the app reads the resource and compares its name with the argument. When the names differ, it changes nothing and rejects with `resource-changed`.
- After a change, `timed-out`, `unreachable`, `response-too-large` and `unreadable-response` do not say whether the service made the change. The frontend reads the data again and does not repeat the change by itself.
- Strings in the results come from the service without changes. The app removes only links that do not use HTTP or HTTPS.
- Every command in the following tables also takes `connectionId`.

#### Issues

`sentry` and `glitchtip` support these commands:

| Command                    | Arguments                              | Result                          | Purpose                                                    |
| -------------------------- | -------------------------------------- | ------------------------------- | ---------------------------------------------------------- |
| `issue_organizations_list` | `cursor?`                              | `ServiceData<OrganizationPage>` | List a page of the credential's organizations              |
| `issue_projects_list`      | `organization`, `cursor?`              | `ServiceData<ProjectPage>`      | List a page of the projects of an organization             |
| `issues_list`              | `organization`, `query?`, `cursor?`    | `ServiceData<IssuePage>`        | List up to 50 issues. The default query is `is:unresolved` |
| `issue_read`               | `organization`, `issueId`              | `ServiceData<Issue>`            | Read one issue                                             |
| `issue_latest_event_read`  | `organization`, `issueId`              | `ServiceData<IssueEvent>`       | Read the exceptions of the latest event                    |
| `issue_resolve`            | `organization`, `issueId`, `issueName` | `Issue`                         | Resolve an issue                                           |
| `issue_ignore`             | `organization`, `issueId`, `issueName` | `Issue`                         | Ignore an issue                                            |

- `OrganizationPage`: `organizations` and `nextCursor` (or `null` on the last page). `Organization`: `slug` and `name`. The argument `organization` is the slug.
- `ProjectPage`: `projects` (`id`, `slug` and `name`) and `nextCursor`.
- `IssuePage`: `issues` and `nextCursor` (or `null` on the last page).
- `Issue`: `id`, `name`, `title`, `culprit`, `level` (`sample`, `debug`, `info`, `warning`, `error`, `fatal` or `unknown`), `status` (`unresolved`, `resolved`, `ignored` or `other`), `project` (`id`, `slug`, `name`), `eventCount`, `userCount`, `firstSeen`, `lastSeen` and `webUrl`. `name` is the short ID, or the title of an issue without one. The argument `issueName` is this value.
- `IssueEvent`: `id`, `title`, `message`, `platform`, `receivedAt` and `exceptions`. An exception has `type`, `value` and `frames`, and a frame has `file`, `function`, `line` and `inApp`. The last frame is the newest one.
- Dates are strings in the format of the service.
- The region of a `sentry` connection is the data storage location of its organizations. The app calls `us.sentry.io` for `us` and `de.sentry.io` for `eu`, because `sentry.io` does not return the data of an organization in the EU. A user with organizations in both regions adds one connection for each region.
- Reading needs the token scopes `org:read` and `event:read`. Resolving and ignoring need `event:write`.

#### Grafana

| Command                   | Arguments                           | Result                       | Purpose                                      |
| ------------------------- | ----------------------------------- | ---------------------------- | -------------------------------------------- |
| `grafana_alerts_list`     | none                                | `ServiceData<Alert[]>`       | List the firing alerts that nothing silences |
| `grafana_dashboards_list` | `query?`, `page?`                   | `ServiceData<DashboardPage>` | List up to 100 dashboards                    |
| `grafana_dashboard_read`  | `uid`                               | `ServiceData<Dashboard>`     | Read a dashboard and its list of panels      |
| `grafana_silence_create`  | `matchers`, `durationMs`, `comment` | `Silence`                    | Create a silence that starts now             |

- `Alert`: `fingerprint`, `name`, `labels`, `annotations`, `startedAt`, `updatedAt` and `webUrl`.
- `DashboardPage`: `dashboards` and `nextPage` (or `null`). An entry has `uid`, `title`, `folder`, `tags` and `webUrl`. When the last page is full, `nextPage` names an empty page, because Grafana does not report the number of pages.
- `Dashboard`: `uid`, `title`, `description`, `folder`, `tags`, `updatedAt`, `webUrl` and `panels`. A panel has `id`, `title`, `description` and `kind`. The app does not read the data of the panels.
- `matchers` is a list of `{ name, value, isRegex?, isEqual? }` with the defaults `false` and `true`. The list defines everything that the silence affects, so the confirmation shows it completely. At least one matcher must select a value that is not empty. To silence one alert, use all of its labels.
- `durationMs` is from one minute to one year. `comment` has 1 to 1000 characters.
- `Silence`: `id`, `matchers`, `startsAtMs` and `endsAtMs`.
- The role Viewer can read. Creating a silence needs the role Editor, or the permission `alert.instances:create`.
- The app reads the namespace of the organization from `GET /api/frontend/settings`. Grafana documents this endpoint, but defines the field `namespace` only in its source.
- The app uses the Alertmanager API of Grafana (`/api/alertmanager/grafana/api/v2`) for alerts and silences. Grafana defines it in its source, but not in its stable API reference.

#### Cloudflare

| Command                              | Arguments                           | Result                                | Purpose                                                 |
| ------------------------------------ | ----------------------------------- | ------------------------------------- | ------------------------------------------------------- |
| `cloudflare_accounts_list`           | `page?`                             | `ServiceData<Page<Account>>`          | List the accounts of the credential                     |
| `cloudflare_zones_list`              | `page?`                             | `ServiceData<Page<Zone>>`             | List the zones                                          |
| `cloudflare_pages_projects_list`     | `accountId`, `page?`                | `ServiceData<Page<PagesProject>>`     | List the Pages projects with their latest deployment    |
| `cloudflare_pages_deployments_list`  | `accountId`, `projectName`, `page?` | `ServiceData<Page<PagesDeployment>>`  | List the deployments of a Pages project                 |
| `cloudflare_workers_list`            | `accountId`, `page?`                | `ServiceData<Page<Worker>>`           | List the Workers with the time of their last deployment |
| `cloudflare_worker_deployments_list` | `accountId`, `workerName`, `page?`  | `ServiceData<Page<WorkerDeployment>>` | List the deployments of a Worker, the active one first  |
| `cloudflare_dns_records_list`        | `zoneId`, `search?`, `page?`        | `ServiceData<Page<DnsRecord>>`        | List the DNS records of a zone                          |
| `cloudflare_dns_record_create`       | `zoneId`, `zoneName`, `record`      | `DnsRecord`                           | Create a record                                         |
| `cloudflare_dns_record_update`       | `zoneId`, `expected`, `record`      | `DnsRecord`                           | Replace the editable content of a record                |
| `cloudflare_dns_record_delete`       | `zoneId`, `expected`                | none                                  | Delete a record                                         |
| `cloudflare_cache_purge`             | `zoneId`, `zoneName`, `scope`       | none                                  | Delete content from the cache of a zone                 |
| `cloudflare_alert_types_list`        | `accountId`                         | `ServiceData<AlertType[]>`            | List the alert types that the account can use           |

- `Page<T>`: `items` and `nextPage` (or `null` on the last page). Pages start at 1.
- `Account`: `id` and `name`. `Zone`: `id`, `name`, `status` (`initializing`, `pending`, `active`, `moved` or `unknown`), `paused` and `account`.
- `PagesProject`: `name`, `productionBranch` and `latestDeployment` (or `null`). `PagesDeployment`: `id`, `shortId`, `environment` (`production`, `preview` or `unknown`), `status` (`queued`, `running`, `succeeded`, `failed`, `canceled`, `skipped` or `unknown`), `stage`, `branch`, `commitHash`, `commitMessage`, `createdAt` and `webUrl`.
- `Worker`: `id`, `name`, `updatedAt` and `deployedAt`. `WorkerDeployment`: `id`, `source`, `message`, `author`, `createdAt` and `versions`, a list of `{ id, percentage }`.
- `DnsRecord`: `id`, `name`, `type`, `content`, `ttl` (`1` means automatic), `proxied`, `proxiable`, `priority`, `comment` and `editable`.
- `record` is `{ type, name, content, ttl?, proxied?, priority?, comment? }`. `type` is `A`, `AAAA`, `CNAME`, `MX`, `NS`, `PTR` or `TXT`. The app can only list and delete records of other types, because they have structured data. `ttl` is `1` or from 30 to 86400. `priority` is required for `MX` and not allowed for other types. Only `A`, `AAAA` and `CNAME` can use `proxied: true`. An update sends the complete content, so an absent optional field gets its default value. Tags and settings that the app does not show stay unchanged.
- `expected` is `{ id, name, type, content }` of the record that the user confirmed. When one of these values changed at the service, the app changes nothing.
- `scope` is `{ type: "everything" }` or `{ type: "urls", urls }` with 1 to 100 URLs.
- `AlertType`: `id`, `name`, `description`, `category` and `filters`. A filter has `key`, `isRequired`, `acceptsMany` and `values` (`{ id, description }`). `values` is empty when Cloudflare does not list them, for example for zone IDs. The list needs the token permission Notifications Read.
- Token permissions: Zone Read, DNS Read, Pages Read and Workers Scripts Read for reading. DNS Write for changes of records and Cache Purge for a purge. A new record and a purge also need Zone Read, because the app checks the name of the zone.

#### PostHog

| Command                      | Arguments                       | Result                                | Purpose                                             |
| ---------------------------- | ------------------------------- | ------------------------------------- | --------------------------------------------------- |
| `posthog_organizations_list` | `page?`                         | `ServiceData<Page<Organization>>`     | List the organizations of the credential            |
| `posthog_projects_list`      | `organizationId`, `page?`       | `ServiceData<Page<Project>>`          | List the projects of an organization                |
| `posthog_insights_list`      | `projectId`, `search?`, `page?` | `ServiceData<Page<InsightSummary>>`   | List the saved insights, the last changed one first |
| `posthog_insight_read`       | `projectId`, `insightId`        | `ServiceData<Insight>`                | Read an insight with its result                     |
| `posthog_dashboards_list`    | `projectId`, `search?`, `page?` | `ServiceData<Page<DashboardSummary>>` | List the dashboards                                 |
| `posthog_dashboard_read`     | `projectId`, `dashboardId`      | `ServiceData<Dashboard>`              | Read a dashboard and its tiles without results      |
| `posthog_alerts_list`        | `projectId`, `page?`            | `ServiceData<Page<Alert>>`            | List the insight alerts                             |

- `Page<T>` is the type of the [Cloudflare commands](#cloudflare). `Organization` and `Project`: `id` and `name`.
- `InsightSummary`: `id` (the short ID), `name`, `description`, `kind` (the PostHog query kind, for example `TrendsQuery`), `updatedAt` and `webUrl`.
- `Insight` has the fields of `InsightSummary`, `calculatedAt` and `result`. PostHog calculates a result when it has no recent one. `result` is one of these objects:
  - `{ type: "series", series }`. A series has `label`, `points` (`{ label, value }`) and `total`.
  - `{ type: "funnel", groups }`. A group has `breakdown` and `steps` (`{ name, count }`).
  - `{ type: "table", columns, rows }` with the first 1000 rows. A cell is any JSON value.
  - `{ type: "unsupported" }`, when there is no result or the app does not know its form, for example retention and paths. The frontend shows `webUrl` then.
- The PostHog API reference does not define the form of a result. The app follows the types of the PostHog web app and returns `unsupported` for everything else.
- `DashboardSummary`: `id`, `name`, `description`, `pinned` and `webUrl`. `Dashboard` has these fields and `tiles`: `{ type: "insight", insight }` with an `InsightSummary`, `{ type: "text", text }` or `{ type: "unsupported" }`. The frontend reads each insight with `posthog_insight_read`.
- `Alert`: `id`, `name`, `insightName` (or `null`) and `enabled`. The list needs the scope `alert:read`.
- The app asks PostHog to omit the results of the tiles. PostHog honors this only for its new dashboards, so a large dashboard can fail with `response-too-large`.
- API key scopes: `organization:read`, `project:read`, `insight:read` and `dashboard:read`. A key that is limited to one project possibly cannot list organizations. The frontend must also accept a project ID that the user enters.

#### Supabase

| Command                        | Arguments   | Result                     | Purpose                                 |
| ------------------------------ | ----------- | -------------------------- | --------------------------------------- |
| `supabase_projects_list`       | none        | `ServiceData<Project[]>`   | List the projects of the credential     |
| `supabase_project_health_read` | `projectId` | `ServiceData<Component[]>` | Read the health of a project's services |

- `Project`: `id` (the project ref), `name`, `organization` (its slug), `region`, `status`, `createdAt` and `webUrl`. `status` is `healthy`, `unhealthy`, `inactive` (paused), `changing`, `failed`, `removed` or `unknown`.
- `Component`: `name` (`auth`, `db`, `pooler`, `realtime`, `rest` or `storage`), `status` (`healthy`, `starting`, `unhealthy` or `unknown`) and `error`.
- A scoped access token needs read access to Projects (account-wide), or to Organization projects, and to Project settings.

#### Search Console

| Command                           | Arguments         | Result                          | Purpose                                |
| --------------------------------- | ----------------- | ------------------------------- | -------------------------------------- |
| `search_console_sites_list`       | none              | `ServiceData<Site[]>`           | List the sites of the Google account   |
| `search_console_performance_read` | `siteId`, `input` | `ServiceData<PerformanceRow[]>` | Read clicks, impressions and positions |
| `search_console_sitemaps_list`    | `siteId`          | `ServiceData<Sitemap[]>`        | List the sitemaps with their problems  |

- `Site`: `id` (a URL or a value such as `sc-domain:example.com`) and `permission` (`owner`, `full`, `restricted`, `unverified` or `unknown`). Google gives no data for an `unverified` site.
- `input` is `{ startDate, endDate, dimension?, limit? }`. The dates are `YYYY-MM-DD` in Pacific Time. `dimension` is `date`, `query`, `page`, `country` or `device`. Without it, the result has one row with the totals. `limit` is from 1 to 1000 and is 100 by default.
- `PerformanceRow`: `key` (the value of the dimension, or `null`), `clicks`, `impressions`, `ctr` (from 0 to 1) and `position`.
- `Sitemap`: `url`, `webUrl`, `submittedAt`, `downloadedAt`, `pending`, `isIndex`, `errors` and `warnings`.

#### Firebase

| Command                  | Arguments                 | Result                            | Purpose                                          |
| ------------------------ | ------------------------- | --------------------------------- | ------------------------------------------------ |
| `firebase_projects_list` | `pageToken?`              | `ServiceData<TokenPage<Project>>` | List the Firebase projects of the Google account |
| `firebase_apps_list`     | `projectId`, `pageToken?` | `ServiceData<TokenPage<App>>`     | List the apps of a project                       |

- `TokenPage<T>`: `items` and `nextPageToken` (or `null` on the last page).
- `Project`: `id`, `name` and `webUrl`.
- `App`: `id`, `name`, `platform` (`ios`, `android`, `web` or `unknown`) and `namespace`, which is the bundle ID or the package name.

#### Notifications of a connection

| Command                   | Arguments                                            | Result                      | Purpose                                                           |
| ------------------------- | ---------------------------------------------------- | --------------------------- | ----------------------------------------------------------------- |
| `relay_read`              | none                                                 | `RelayInfo`                 | Read the relay and the state of the connection to it              |
| `relay_update`            | `server` or `null`                                   | `RelayInfo`                 | Select a relay. `null` selects the default one                    |
| `notifications_list`      | none                                                 | `ConnectionNotifications[]` | List the connections that have notifications                      |
| `notifications_enable`    | `connectionId`, `eventSource`                        | `ConnectionNotifications`   | Turn notifications on for this device                             |
| `notifications_disable`   | `connectionId`                                       | `ConnectionNotifications`   | Turn notifications off for this device only                       |
| `notifications_delete`    | `connectionId`, `connectionName`                     | `DeletedNotifications`      | Delete the notifications of a connection for all devices          |
| `notification_register`   | `connectionId`, `target`, `resourceName`             | `ConnectionNotifications`   | Register the endpoint with the service                            |
| `notification_unregister` | `connectionId`, `registrationId`, `registrationName` | `ConnectionNotifications`   | Remove one registration at the service                            |
| `notification_url_read`   | `connectionId`                                       | `{ url }`                   | Read the endpoint URL for a user who registers it without the app |
| `notification_texts_set`  | `texts`                                              | none                        | Store the translated texts for the notifications of a check       |

- `RelayInfo`: `url`, `acceptInsecureHttp`, `isDefault`, `connection` and `failure` (a `CommandError` or `null`). `connection` is `idle` (no stream is necessary), `connecting`, `connected` or `failed`. The app connects again by itself. iOS and Android have no stream, so the value there is `idle` or `failed`.
- `server` is `{ type: "url", url, acceptInsecureHttp }` with the rules of a connection. All devices of the user share the selected relay.
- A new relay does not have the endpoints of the old one. The app deletes its device at the old relay, and the state of the existing notifications becomes `other-relay`.
- `ConnectionNotifications`: `connectionId`, `serviceId`, `eventSource`, `state`, `registrations` and `createdAtMs`. `eventSource` is `webhook` or `check-request`. The [event sources](servers-delidev-relay-contract.md#event-sources) list what each service supports. `state` has one of these values:
  - `active`: the relay sends the events to this device.
  - `pending`: the app did not reach the relay yet. It tries again by itself.
  - `off`: the user turned the notifications off on this device.
  - `missing`: the relay does not have the endpoint any more.
  - `other-relay`: the endpoint belongs to a relay that the user does not use any more.
- `notifications_enable` creates an endpoint when the connection has none, which needs the relay. When the connection has one, for example from another device, the command turns it on for this device. It rejects with `notifications-exist` when the existing endpoint has another event source or the state `missing` or `other-relay`. The frontend then offers to delete the notifications and to set them up again.
- After `notifications_disable`, the device keeps its subscription and ignores the events, because the relay deletes an endpoint without a subscription. iOS shows the events itself, so the app ends the subscription there. When no other device subscribes, the endpoint is then lost, and `notifications_enable` returns the state `missing`.
- `notifications_delete` first removes the registrations of the app at the service. `DeletedNotifications` contains `remaining`, the registrations that the app could not remove, each with a `failure`. The app forgets them, so the frontend shows the steps to remove them. A registration at a server that the connection does not use any more fails with `resource-changed`, because the app no longer has the credential for that server. The command also works without the relay. The endpoint then stays there until every device ended its subscription.
- After `connection_delete`, the app ends its subscription. It does not change the service, because the user confirmed only the deletion of the connection. When the connection has registrations, the frontend first offers `notifications_delete`.

##### Registrations

The frontend first calls `notifications_enable` with `webhook`. Then the user selects `notification_register`, or adds the URL of `notification_url_read` at the service.

| `target`                                                   | Service      | `resourceName`                 | What the app creates                                                      | Access                                                                     |
| ---------------------------------------------------------- | ------------ | ------------------------------ | ------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| `{ type: "issue-project", organization, project }` (slugs) | `sentry`     | Name of the project            | `service-hook` for `event.alert`                                          | `project:read` and `project:write`. The removal needs `project:admin`      |
| `{ type: "issue-project", organization, project }` (slugs) | `glitchtip`  | Name of the project            | `project-alert` for each issue and for uptime monitors                    | `project:read` and `project:write`. The removal needs `project:admin`      |
| `{ type: "grafana-contact-point" }`                        | `grafana`    | Title of the new contact point | `contact-point`                                                           | Role Editor, Grafana 13 or later                                           |
| `{ type: "cloudflare-account", accountId, alertTypes }`    | `cloudflare` | Name of the account            | `notification-policies`: one destination and a policy for each alert type | A token with Account Settings Read and Notifications Write                 |
| `{ type: "posthog-alert", projectId, alertId }`            | `posthog`    | Name of the alert              | `alert-destination`                                                       | `alert:read`, `alert:write` and `hog_function:write`                       |
| `{ type: "supabase-project", projectId }`                  | `supabase`   | Name of the project            | `platform-webhook`                                                        | Platform webhooks (read and write), and the access that lists the projects |

- The third column is the text that the confirmation shows. The app reads the resource and rejects with `resource-changed` when its name differs. The title of a contact point is new, so the frontend proposes a unique one with at most 100 characters.
- `alertTypes` is a list of `{ type, filters? }` with 1 to 50 values of `cloudflare_alert_types_list`. `filters` maps each key to a list of values. When one policy fails, the app removes what it created before.
- A registration has `id`, `kind` (the value in the fourth column), `name` (the `resourceName`) and `createdAtMs`. The vault contains the IDs of the created resources.
- `notification_register` rejects with `registration-unavailable` when the service does not offer the registration: a Sentry project without the feature `servicehooks` or a Grafana version without the API. The user can still add the URL.
- Supabase answers an organization without webhooks with HTTP 403 and the code `access_disabled` (its guide) or `webhooks_access_disabled` (its API schema). When the connection has no other registration, the app then deletes the webhook endpoint, creates one for check requests and returns it. The frontend sees the change in `eventSource` and shows the limits of check requests.
- For `supabase`, the app selects the events `v1.project.paused`, `v1.project.restored`, `v1.project.removed`, `v1.project.transferred`, `v1.project.status.changed` and `v1.project.secrets.leaked`. The API requires a signing secret. The app sends a random one and does not store it, because the secret in the URL identifies the sender.
- The removal changes nothing and rejects with `resource-in-use` when the user added something of their own: another recipient in the GlitchTip alert, another integration in the contact point, another destination in a policy, or a policy that uses the destination of the app. Grafana also refuses to delete a contact point that an alert rule or a notification policy uses. A resource that does not exist any more is not an error. The app finds a renamed project of Sentry or GlitchTip by its ID. When the organization has another slug, the removal rejects with `resource-changed`, because the resource can still exist.
- Firebase and Search Console have no registration. A Firebase user deploys the function of the [relay](servers-delidev-relay-contract.md#event-sources) with the URL of `notification_url_read`.
- `notification_url_read` is the only command whose result contains a secret. The frontend shows the URL only after the user asks for it, does not store it and does not log it.

##### Texts of a check

- `texts` has the fields `sitemapErrors`, `sitemapWarnings`, `projectHealthy`, `projectUnhealthy`, `projectInactive`, `projectFailed` and `projectRemoved`. Each one has 1 to 200 characters on one line. The frontend sends them when the app starts and when the language changes. A notification of a check has the sitemap URL or the project name as its title and this text as its body. Without the texts, the body is the name of the connection.

#### Settings sync commands

| Command              | Arguments                   | Result       | Purpose                                                         |
| -------------------- | --------------------------- | ------------ | --------------------------------------------------------------- |
| `sync_read`          | none                        | `SyncStatus` | Read the state without a request                                |
| `sync_sign_in_start` | none                        | `SignIn`     | Prepare the Google sign-in for the application data folder      |
| `sync_sign_in_wait`  | `signInId`, `completedText` | `SyncStatus` | Wait for the user, store the sign-in and look for a copy        |
| `sync_set_up`        | `passphrase`                | `SyncStatus` | Create the copy with a new passphrase                           |
| `sync_unlock`        | `passphrase`                | `SyncStatus` | Open the existing copy and merge it                             |
| `sync_run`           | none                        | `SyncStatus` | Sync now                                                        |
| `sync_turn_off`      | none                        | `SyncStatus` | End sync on this device. The vault and the copy stay            |
| `sync_copy_delete`   | `account`                   | `SyncStatus` | Delete the copy in Google Drive. The vaults of all devices stay |

- `SyncStatus`: `available`, `state`, `account` (the email address of the Google account, or `null`), `copyExists` (`true`, `false`, or `null` until the app asked Google), `lastSyncedAtMs` (or `null`) and `failure` (the `CommandError` of the last sync, or `null`). `available` is `false` when this build or platform has no Google sign-in.
- `state` is `off`, `passphrase-needed` or `on`. With `passphrase-needed`, the next step is `sync_unlock` when `copyExists` is `true` and `sync_set_up` when it is `false`.
- `sign_in_open` and `sign_in_cancel` also work for the sign-in of `sync_sign_in_start`. A new sign-in with the same account keeps the passphrase setup.
- A passphrase has 12 to 1000 characters. No command returns it, and the app does not store it.
- `sync_set_up` rejects with `sync-copy-exists` when Google Drive has a copy. The frontend then asks for its passphrase and calls `sync_unlock`.
- After `sync-copy-unreadable`, the user can enter the passphrase of a new copy with `sync_unlock`, or delete the copy. After `sync-copy-missing`, the user can call `sync_copy_delete`, which then only forgets the old copy, and set up a new one.
- The confirmation of `sync_copy_delete` names the Google account and says that a lost copy ends the sync of all devices. `account` is the value of the status.

#### Errors

`CommandError` contains `code` and the optional `field` and `retryAfterMs`:

| `code`                       | Meaning                                                                                                                                                                                                                     |
| ---------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid-argument`           | An argument is not valid. `field` is `displayName`, `server`, `credential`, `resource`, `query`, `matchers`, `duration`, `comment`, `record`, `urls`, `completedText`, `eventSource`, `alertTypes`, `texts` or `passphrase` |
| `insecure-http-not-accepted` | The server URL uses HTTP and `acceptInsecureHttp` is not `true`                                                                                                                                                             |
| `credential-required`        | The server changed and the request has no credential                                                                                                                                                                        |
| `connection-not-found`       | No connection has the ID                                                                                                                                                                                                    |
| `vault-damaged`              | The vault file cannot be decrypted or parsed                                                                                                                                                                                |
| `vault-key-missing`          | A vault file exists, but secure storage has no key for it                                                                                                                                                                   |
| `vault-unsupported-version`  | A newer app version wrote the vault file                                                                                                                                                                                    |
| `vault-not-damaged`          | `vault_reset` found a readable vault and did nothing                                                                                                                                                                        |
| `secure-storage-unavailable` | The operating system's secure storage does not exist, is locked or refused the request                                                                                                                                      |
| `storage-failed`             | A local file cannot be read or written                                                                                                                                                                                      |
| `wrong-service`              | The command does not support the service of the connection                                                                                                                                                                  |
| `credential-missing`         | This device has no credential for the connection                                                                                                                                                                            |
| `credential-expired`         | The service rejected the credential (HTTP 401) or the refresh of a sign-in                                                                                                                                                  |
| `sign-in-unavailable`        | This build or platform has no sign-in with the service or access                                                                                                                                                            |
| `sign-in-not-found`          | The sign-in ended, or another command already waits for it                                                                                                                                                                  |
| `sign-in-denied`             | The user or the service refused the access                                                                                                                                                                                  |
| `sign-in-expired`            | The user did not finish the sign-in in time                                                                                                                                                                                 |
| `sign-in-canceled`           | `sign_in_cancel` or a new sign-in ended this one                                                                                                                                                                            |
| `sign-in-failed`             | The service rejected the sign-in, or the app cannot receive its answer                                                                                                                                                      |
| `browser-unavailable`        | The operating system did not open a browser                                                                                                                                                                                 |
| `permission-denied`          | The credential does not give this access (HTTP 403)                                                                                                                                                                         |
| `resource-not-found`         | The service has no such resource, or hides it (HTTP 404 or 410)                                                                                                                                                             |
| `resource-changed`           | The resource does not have the confirmed name, or the account of settings sync changed during the call                                                                                                                      |
| `rate-limited`               | Too many requests (HTTP 429). `retryAfterMs` is set when the service names a wait time                                                                                                                                      |
| `request-rejected`           | The service rejected the content of the request (another HTTP 4xx)                                                                                                                                                          |
| `service-failed`             | The service failed (HTTP 5xx)                                                                                                                                                                                               |
| `unreachable`                | No connection to the server                                                                                                                                                                                                 |
| `tls-failed`                 | The server has no trusted certificate or does not use TLS, or this device has no trusted certificates                                                                                                                       |
| `timed-out`                  | The server did not finish its response in time                                                                                                                                                                              |
| `redirect-refused`           | The server sent a redirect that the app does not follow                                                                                                                                                                     |
| `response-too-large`         | The response is larger than 8 MiB                                                                                                                                                                                           |
| `unreadable-response`        | The response does not have the documented format                                                                                                                                                                            |
| `relay-unreachable`          | No connection to the relay, or the relay is not available now                                                                                                                                                               |
| `relay-limited`              | This device reached a limit of the relay                                                                                                                                                                                    |
| `relay-failed`               | The relay rejected the request, or its answer does not have the documented format                                                                                                                                           |
| `notifications-exist`        | The connection already has notifications that do not fit the request                                                                                                                                                        |
| `notifications-not-found`    | The connection has no notifications                                                                                                                                                                                         |
| `registration-unavailable`   | The service does not offer the registration for this resource                                                                                                                                                               |
| `registration-not-found`     | The connection has no registration with the ID                                                                                                                                                                              |
| `resource-in-use`            | Something that the user made at the service uses the resource                                                                                                                                                               |
| `sync-not-set-up`            | Settings sync is off on this device or has no passphrase yet                                                                                                                                                                |
| `sync-copy-exists`           | Google Drive already has a copy                                                                                                                                                                                             |
| `sync-copy-missing`          | Google Drive has no copy any more. The app does not create it again by itself                                                                                                                                               |
| `sync-copy-unreadable`       | The key of this device does not open the copy. Another device created a new one, or the copy is damaged                                                                                                                     |
| `sync-copy-too-large`        | The copy is larger than 5 MB                                                                                                                                                                                                |
| `sync-unsupported-version`   | A newer app version wrote the copy                                                                                                                                                                                          |
| `sync-passphrase-wrong`      | The passphrase does not open the copy                                                                                                                                                                                       |
| `sync-conflict`              | Other devices changed the copy during five attempts. The app tries again later                                                                                                                                              |
| `internal`                   | A defect in the app                                                                                                                                                                                                         |

### OAuth

Use the system browser and PKCE where the service supports it. Do not embed a client secret and depend on its secrecy. A service whose OAuth flow needs a confidential client uses a user-supplied token instead.

| Service ID                   | Flow                                       | Platforms                | Scopes for `read`                                                                                          | More scopes for `read-write` |
| ---------------------------- | ------------------------------------------ | ------------------------ | ---------------------------------------------------------------------------------------------------------- | ---------------------------- |
| `sentry`                     | Device authorization                       | All                      | `org:read event:read`                                                                                      | `event:write`                |
| `cloudflare`                 | Authorization code with PKCE, loopback URL | Linux, macOS and Windows | `account-settings.read zone.read dns.read page.read workers-scripts.metadata_read offline_access`          | `dns.write cache.purge`      |
| Settings sync                | Authorization code with PKCE, loopback URL | Linux, macOS and Windows | `https://www.googleapis.com/auth/drive.appdata`                                                            | Not available                |
| `search_console`, `firebase` | Authorization code with PKCE, loopback URL | Linux, macOS and Windows | `https://www.googleapis.com/auth/webmasters.readonly`, `https://www.googleapis.com/auth/firebase.readonly` | Not available                |

- The build receives the public client IDs in the environment variables `DELIDEV_SENTRY_OAUTH_CLIENT_ID`, `DELIDEV_CLOUDFLARE_OAUTH_CLIENT_ID` and `DELIDEV_GOOGLE_OAUTH_CLIENT_ID`. Without one, `services_list` reports the method as not available. These values are not secrets. Never add a client secret.
- With `notifications: true`, the sign-in to `sentry` also asks for `project:read project:write`. The app does not ask for `project:admin`, which the deletion of a service hook needs, because this scope can also delete projects. The user deletes the hook in Sentry.
- The app has no sign-in scope for the notifications of `cloudflare`. Cloudflare returns its scope catalog only to a signed-in account, and its documentation does not name the scope. Users of the automatic registration need a token. Confirm the name when you register the client.
- Client registrations:
  - Sentry: an OAuth application of the type Public.
  - Cloudflare: an OAuth client with the token authentication method `none`, the grant types `authorization_code` and `refresh_token`, every scope of the table and the redirect URLs `http://127.0.0.1:28417`, `http://127.0.0.1:28418` and `http://127.0.0.1:28419`. Cloudflare does not document rules for loopback redirect URLs, so the app uses only these ports.
    - The app needs `account-settings.read` to list the accounts. Without it, Cloudflare can return an empty list.
    - The names come from the scope catalog of Cloudflare, `GET /oauth/scopes`. One scope that the client does not have ends every sign-in with `invalid_scope`.
    - The catalog also has the narrower `pages.metadata_read`. Cloudflare does not document which scopes the client of a third party can use, and other developers report that it refuses this one. The app therefore requests `page.read`. Confirm this when you register the client.
  - Google: a client of the type Desktop app, in a project with the Search Console API, the Firebase Management API and the Google Drive API. Google classifies the scope `drive.appdata` as non-sensitive.
- Browser sign-in is not available on Android and iOS. Google does not support loopback and custom scheme redirects there and requires its platform libraries, which need a native plugin in the mobile host projects. Users of `cloudflare` can use a token on these platforms. Until the plugin exists, `search_console`, `firebase` and settings sync work only on desktop.
- The loopback server accepts only a request with the random `state` of the current sign-in. It answers with plain text and stops after the sign-in.
- The tokens of a sign-in belong to one device and are not synced, because a refresh on one device can end the refresh token of another one. Sentry replaces the refresh token on each refresh. After settings sync, the user signs in again on the other device. A connection with a token works without another step.
- The app refreshes an access token one minute before it expires, one refresh at a time, also when several app processes run. When the service rejects the refresh, the connection reports `credential-expired` and the user signs in again.
- Deleting a connection deletes its tokens on the device and does not revoke them at the service. A revocation at Google would end the sign-ins of all devices and of both Google services.

### Notifications

- The [relay](servers-delidev-relay-contract.md) starts every notification of this feature. iOS and Android receive push notifications. The desktop app keeps an event stream to the relay open while it runs and shows local notifications. It receives nothing when it is closed.
- The app does not schedule its own background checks on any platform.
- The app contacts the relay only when a connection has notifications. It then registers itself as a device and subscribes to the endpoints of the vault. When the relay does not know the device any more, the app registers a new one and subscribes again. It contacts the relay at least once each week while it runs, also when it has no stream.
- After a failure, the app connects again with a delay that grows from one second to five minutes. A stream without a message for 75 seconds has failed. Only one process of the app opens the stream, because a new stream of a device ends the older one.
- The app remembers the last 512 event and check IDs on the device and handles each one time. It ignores an event of a connection without notifications on this device. The title of a notification is the title of the event, and the body is the name of the connection.
- When the user enables notifications for a connection, the app creates a relay endpoint and, after the user confirms, registers it with the service. The [event sources](servers-delidev-relay-contract.md#event-sources) define what the app registers and what the user does.
- Automatic registration needs write access. The first connection asks only for the access that its other features need. The app asks for the write access when the user selects automatic registration.
- For every service that sends webhooks, the user can add the endpoint URL without the app. The app then shows the URL and the steps, and needs no write access.
- The app stores the ID of each registration that it creates in the vault. It changes or deletes only these registrations and does not change other alert settings of the user. When it deletes an endpoint, it also deletes the registration, or shows the steps when it has no write access.
- The endpoint secret and the subscription secret are part of the connection in the vault. Another device that receives the connection through settings sync or a QR transfer subscribes to the same endpoint, so the user sets up each service one time.
- A check request from the relay starts the app in the background. The app reads the connection from the vault, asks the service for changes since the last check and shows a local notification for each new problem. This work runs without the frontend and without the Tauri setup.
- A check reads only a connection that has check requests on this device, whatever the relay asks for. The first check runs when the user enables the notifications. It shows nothing and remembers the current state. A failed request keeps the remembered state. When the system does not show a notification, the app also keeps the old state for it, so that the next check reports the problem again. After a rate limit, a check sends no other request.
  - For `search_console`, a problem is new when the number of errors or warnings of a sitemap is higher than at the last check. A sitemap that the app sees for the first time counts from zero, but only in a site that the app knows. The app skips sites that the user did not verify.
  - For `supabase`, the app reports a project whose status changed to `healthy`, `unhealthy`, `inactive`, `failed` or `removed`. It ignores the status `changing` and a status that it does not know.
  - One check of a connection shows at most 10 notifications.
- iOS and Android can delay or discard a check request, and iOS discards it when the user force quits the app. The app states this limit where the user enables notifications for a source that uses check requests.
- Users can change the relay URL to a relay that they host. The default is `https://delidev.api.delino.io`.
- The shared Rust code handles the messages of a push and a changed push token. The [native host projects](apps-delidev-foundation.md#mobile-projects) of iOS and Android must give the token to the app, call the code for each message and ask for the permission to show notifications. They do not do this yet, so the mobile app receives no notification.

### Screens

- AnyDash is one [tool of the app](apps-delidev-foundation.md#app-shell-and-tools), and all its routes start with `#/anydash`. That route is the home screen of AnyDash, `#/anydash/add` and `#/anydash/add/<service ID>` connect a service, and `#/anydash/c/<connection ID>` opens a connection. `#/anydash/c/<connection ID>/notifications` sets up its notifications. The segments after the connection ID belong to the screen of the service.
- A window that is narrower than 860 pixels shows one screen at a time: the home screen of AnyDash, connection, item. A wider one shows the list next to the selected item, and the link back opens the home screen of AnyDash.
- When the vault is not usable, AnyDash shows the reason on all its screens. The other screens of the app stay usable.
- While another screen of the app is open, AnyDash continues the settings sync and the checks, but it reads no summary of a connection.
- The home screen of AnyDash first shows what needs attention: connections without a usable credential, and then the newest 10 problems of all connections. The list of all connections follows.
- A screen shows placeholders during its first request. After a failure, it shows the last successful data, its time and the reason. A failure that needs another credential links to the form for it.
- Every change asks for a confirmation. The dialog stays open when the change fails, and says when the app does not know whether the service made it.
- The focus goes to the title of a new screen, and back to the control that opened a dialog.
- The screen of a service opens with the organization or project that the user selected last. The frontend keeps the choice in the `localStorage` of the webview until the connection is deleted.
- The summary of a connection on the home screen of AnyDash uses the first page of each list and at most five organizations or accounts. One that fails does not hide the others.
- With a sign-in that has read access, the controls for changes are not available. The screen offers a new sign-in with write access next to them.
- A silence uses all labels of the alert. The dialog shows them.
- A failed Pages deployment, a broken Supabase project, a firing alert and an unresolved issue need attention on the home screen of AnyDash. A canceled deployment and a paused project do not.
- The form for a DNS record completes a name with the zone, and the confirmation shows the complete name and the content. The app offers no form for a record that is not `editable`.
- A chart shows at most five series. Its values are also in a table, and the arrow keys select a position.
- When a PostHog key cannot list the organizations, the user enters the ID of a project.
- The periods of the search performance end three days before today in Pacific Time, because Google publishes the data late.
- An issue shows the frames of the app's own code when the event has them, the newest one first.
- Before the user turns on notifications, the screen names the relay and says what it does with an event. Every service with webhooks offers the automatic setup and the manual one side by side, except `firebase`, which has only the manual one. `search_console` offers checks and states their limits.
- The endpoint URL is visible only after the user asks for it.
- The dialog that deletes a connection with registrations links to the screen that removes them.
- After `notifications_delete`, the screen lists the registrations of `remaining` with their failures.
- The settings of the app contain the settings sync and the relay in the section of AnyDash. A new relay needs a confirmation that says that the existing notifications must be set up again.
- A new passphrase is entered two times.
- A connection of a service that the frontend does not know shows a notice, because a newer version on another device can add it.

## Storage

### Vault

- Connections, credentials and settings are in one local vault file, encrypted with XChaCha20-Poly1305 and a random vault key. The operating system's secure storage holds the vault key. On iOS, the key is readable after the first unlock and only on this device, so that a check request works while the screen is locked.
- The secure storage is the login keychain on macOS, the data protection keychain on iOS, the Android Keystore on Android, the Credential Manager on Windows and the Secret Service on Linux. When it is not available, the app reports the failure and never stores the key in another place. A Linux session without a Secret Service cannot store connections.
- The vault file is `vault.json` in the data directory of the app. It is a JSON envelope: `format` (`delidev-vault`), `version` (`1`), `keyWraps`, `nonce` and `ciphertext` (both Base64). The cipher authenticates the format and the version. Every write uses a new random nonce, writes a temporary file and renames it. A file lock serializes the app processes.
- `keyWraps` holds copies of the key that are encrypted with another key. The local file has an empty list, and a write keeps entries that the app does not know. The copy of settings sync has an entry for the passphrase.
- The encrypted content has the device ID of the installation and a list of records. A record has a UUID v7 ID, a scope (`synced` or `device`), an update time, the device ID of the last change and a state: live with a typed body, or a tombstone without content. The app keeps record types and connection fields of a newer version unchanged.
- A connection and its credential are separate records, so that a new token does not overwrite a new name from another device. A change of the credential alone therefore does not write the connection record.
- A notification endpoint is a separate `synced` record with the relay URL, the event source and both secrets. It is deleted with its connection. The selected relay is a `synced` record with a fixed ID, so that all devices change the same one. The relay device with its credential, and the endpoints that the user turned off on this device, are `device` records.
- The app never overwrites a vault that it cannot read. `vault_reset` renames a damaged file, or a file without a key, to `vault.unreadable-<uuid>.json` in the same directory. It does not change a vault of a newer version.
- Cached service data stays on the device, is not synced and is deleted with its connection.
- The cached data is in the cache directory of the app, in `service-data/<connection ID>/`. Only the current user can read the files. They are not encrypted and contain no credential. The app keeps the 64 newest files of each connection. A new credential and `vault_reset` also delete the data. The data belongs to the credential that fetched it, so a late response to a request with an old credential does not change the data of the new one.

- The directory `notifications/` in the data directory of the app contains the IDs of the handled messages, the state of the last checks and the translated texts. Only the current user can read the files. They are not encrypted, contain no credential and are not synced. The file `relay.lock` in the data directory selects the process that opens the stream.

### Settings sync

- Sync is optional. It stores one encrypted copy of the vault in the `appDataFolder` of the user's own Google Drive, with the `drive.appdata` scope. Delino stores no copy.
- The copy has the format of the vault file and a random vault key of its own, because every device has another key for its local file. The user sets a sync passphrase. The app derives a key from it with Argon2id and a random salt, and encrypts the vault key of the copy with the derived key. The passphrase and the derived key never leave the device. The local vault keeps the key of the copy, so the user enters the passphrase one time on each device.
- The entry in `keyWraps` has `type` (`passphrase-argon2id`), `memoryKib`, `iterations`, `parallelism`, `salt`, `nonce` and `ciphertext`. The cipher authenticates the type and the cost. The app uses 64 MiB, 3 iterations and 4 lanes, which RFC 9106 recommends, and rejects a cost above 1 GiB, 16 iterations or 16 lanes. It normalizes the passphrase to Unicode NFC, because keyboards encode the same letter in different ways.
- The copy is the file `delidev-vault.json`. It contains only the records with the scope `synced` and names no device. When two files exist, every device uses the oldest one.
- The app syncs when it starts, five seconds after a change and every 15 minutes while it runs. After a failure, it waits between one and 15 minutes. It does not sync in the background of a closed app.
- Google Drive has no conditional write. The app compares `headRevisionId` immediately before a write. Another device can still write between this check and the write. The replaced change then comes back with the next sync of the device that made it, because each device compares the complete copy with its vault.
- A lost passphrase cannot be recovered. The user can delete the remote copy and start again from a device that still has the vault. The other devices then stop their sync until the user enters the new passphrase.
- The tokens of a sign-in with [OAuth](#oauth), relay device credentials and push tokens belong to one device and are not synced.
- Every record has an update time and a device ID. Merge records one at a time: the latest update wins and a deletion leaves a tombstone. When two update times are equal, a deletion wins, then the higher device ID. A record with the scope `device` never leaves its device. A credential is deleted when another device deleted its connection. A credential record names the server that the user entered it for. When a merge gives the connection another server, the app does not use the credential and reports `credential-missing`, so that it never sends a credential to a server that it does not belong to. Check the remote revision before a write; when it changed, read, merge and try again. Never replace a remote copy that the app cannot decrypt.
- For users without a Google account, one device can transfer its vault to another with a QR code. The code contains a key that expires after one use or five minutes, and the devices transfer the encrypted data on the local network.

## Security

- Credentials stay in the Rust shell and the vault. Commands return data without credentials, and the content security policy blocks remote scripts.
- Requests that carry a credential use HTTPS. A self-hosted server on a private network can use HTTP only after the user accepts a warning for that connection.
- Do not follow a redirect to another origin with a credential. A request that reads data follows at most five redirects inside one origin. A request that changes data follows none.
- A request ends after 30 seconds, and after 10 seconds without a connection. The app reads at most 8 MiB of a response.
- The app uses the trusted certificates and the proxy settings of the operating system. On Android, it trusts only the bundled Mozilla root certificates, because the system verifier needs a Kotlin component in the Android host project. A server with a private certificate authority therefore does not work on Android yet.
- Treat all text from a service as untrusted. Do not render it as HTML.
- Users can require the device's biometric or passcode check to open the app.

## Logging

Use `tracing`. Log the service ID, connection ID, operation, duration and failure class. Never log credentials, passphrases, endpoint URLs, account names or response bodies. The subscriber drops all events of the network crates, whatever `DELIDEV_LOG` contains, because they can contain URLs. It also drops the events of the crates that show notifications, because they can contain titles. Logs stay on the device. Product analytics and error reports follow the [app foundation contract](apps-delidev-foundation.md#product-analytics-and-error-reports).

## Build and Test

- The settings sync runs against a local fixture of Google Drive, including a wrong passphrase, damaged and foreign copies, concurrent revisions and a lost write.
- Unit tests cover vault encryption, a wrong passphrase, damaged data, merge conflicts, tombstones and redirects to another origin.
- The relay client runs against a local fixture of the relay, including a lost device, a lost endpoint, a broken stream and duplicate events.
- Service clients run against local HTTP fixtures, including expired credentials, rate limits and unreadable responses. Tests never call a real service.
- Before a store release, check every service with a real account and check notifications on real iOS and Android devices.
- Run `pnpm check:changed` before each commit.

## Dependencies and Integrations

- The frontend uses [`@delino/ui`](packages-delino-ui-foundation.md) and [`delino-i18n`](packages-delino-i18n-foundation.md), and follows the React app rules and languages of the [localization contract](repository-localization-contract.md).
- Before this feature depends on a Tauri plugin, confirm that the plugin supports the pinned Tauri 3 version on iOS and Android. Write a small native plugin in the app when no maintained plugin does.
- New dependencies follow the [dependency security contract](repository-dependency-security-contract.md).
- Requests use `reqwest` with `rustls` and `ring`. Tauri and the CEF download already use these crates. `sha2` makes the file names of the cached data, and `time` formats the times of a request.
- `argon2` derives the key from the passphrase. It is pinned to an exact version like the other cryptography crates. `icu_normalizer`, which `url` already uses, normalizes the passphrase.
- The relay client is a small module on top of the shared HTTP client. It uses the JSON codec of the [Connect protocol](https://connectrpc.com/docs/protocol/) for the unary RPCs and `WatchEvents`. The official Rust library `connectrpc` is maintained, but its client has an HTTP stack of its own. The app would then need a second implementation of the trusted certificates, the proxy settings, the redirect rules and the limits. The library also needs generated code and has no stable release yet. Compare again when the app needs more than these eight RPCs.
- `tauri-plugin-notification` 3 alpha shows the local notifications. It supports all target platforms. The frontend has no permission for its commands. `Cargo.lock` keeps `notify-rust` at a version that shares `zbus` 5 with the other crates.
- `tauri-plugin-opener` 3 alpha opens the sign-in pages and the web pages of `link_open`. It supports all target platforms. The frontend has no permission for its commands.
- The vault uses `chacha20poly1305` for encryption and `keyring-core` with one store crate for each operating system. These crates are pinned to exact versions. The Linux store is written in Rust, so the app needs no `libdbus`. On Android, the store uses the application context that Tauri registers when the activity starts; a check request that starts the process without the activity must supply this context itself.
- Store publication needs an Apple Developer Program membership, a Google Play developer account, a privacy policy and Google's OAuth verification.

## Change Triggers

- Update the [project index](project-delidev.md) when a path, service ID or identifier changes.
- Update the [relay contract](servers-delidev-relay-contract.md) when registration or notification behavior changes.

## References

- [project-delidev.md](project-delidev.md)
- [apps-delidev-foundation.md](apps-delidev-foundation.md)
- [repository-defaults.md](repository-defaults.md)
- [Google Drive application data folder](https://developers.google.com/workspace/drive/api/guides/appdata)
- [Google Drive scopes](https://developers.google.com/workspace/drive/api/guides/api-specific-auth)
- [Cloudflare API](https://developers.cloudflare.com/api/)
- [PostHog API](https://posthog.com/docs/api)
- [PostHog result types](https://github.com/PostHog/posthog/blob/master/frontend/src/types.ts)
- [Search Console API](https://developers.google.com/webmaster-tools/v1/api_reference_index)
- [Firebase Management API](https://firebase.google.com/docs/reference/firebase-management/rest)
- [Supabase Management API](https://supabase.com/docs/reference/api/introduction)
- [Supabase access tokens](https://supabase.com/docs/guides/platform/access-tokens)
- [Cloudflare OAuth clients](https://developers.cloudflare.com/fundamentals/oauth/create-an-oauth-client/)
- [Sentry API authentication](https://docs.sentry.io/api/auth/)
- [Sentry data storage locations](https://docs.sentry.io/organization/data-storage-location/)
- [Argon2 recommendations](https://www.rfc-editor.org/rfc/rfc9106#section-4)
- [Google Drive uploads](https://developers.google.com/workspace/drive/api/guides/manage-uploads)
- [Connect protocol](https://connectrpc.com/docs/protocol/)
- [Desktop notification markup](https://specifications.freedesktop.org/notification/latest/markup.html)
- [Sentry service hooks](https://docs.sentry.io/api/projects/register-a-new-service-hook/)
- [Grafana Alert notifications API](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/alert-notifications/)
- [Grafana API namespaces](https://grafana.com/docs/grafana/latest/developer-resources/api-reference/http-api/apis/)
- [Cloudflare alerting API](https://developers.cloudflare.com/api/resources/alerting/)
- [PostHog alerts](https://posthog.com/docs/alerts)
- [Supabase platform webhooks](https://supabase.com/docs/guides/platform/webhooks)
- [OAuth for native apps](https://www.rfc-editor.org/rfc/rfc8252)
- [Google OAuth for desktop apps](https://developers.google.com/identity/protocols/oauth2/native-app)
- [Sentry issue API](https://docs.sentry.io/api/events/)
- [GlitchTip API](https://app.glitchtip.com/api/docs)
- [Grafana HTTP API](https://grafana.com/docs/grafana/latest/developers/http_api/)
- [Grafana alerting API definition](https://github.com/grafana/grafana/blob/main/pkg/services/ngalert/api/tooling/post.json)
- [Grafana silence permissions](https://grafana.com/docs/grafana/latest/alerting/set-up/configure-rbac/silence-access/)
