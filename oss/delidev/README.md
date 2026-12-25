# DeliDev push relay

The push relay changes an event of a service, such as a Sentry issue or a Grafana alert, into a notification on the devices of a [DeliDev](../../apps/delidev/README.md) user. Delino will host a relay, and you can run your own. The relay is free and uses the Apache-2.0 license.

The relay sends events to iOS and Android devices as pushes and to the desktop app through an event stream. For a service without webhooks, it asks the app to check the service.

## Run the relay

The [packaging guide](packaging/README.md) shows how to build a container image and how to host a relay. To run it from source, you need the Go toolchain of the root `go.mod` and a PostgreSQL database that only the relay uses. Run these commands in a checkout of the repository:

```sh
export DATABASE_URL='postgres://user:password@127.0.0.1:5432/delidev'
go run ./oss/delidev/cmd/delidev-relay serve
```

The relay applies its migrations when it starts. It listens on `127.0.0.1:8080` and serves unencrypted HTTP/1.1 and HTTP/2. Put a reverse proxy with TLS in front of it. `GET /healthz` returns 200 when the database answers.

| Variable          | Purpose                                                                                                  |
| ----------------- | -------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`    | PostgreSQL URL. Required. It must not name a connection pooler in transaction mode.                      |
| `ADDR`            | Listen address. The default is `127.0.0.1:8080`.                                                         |
| `TRUSTED_PROXIES` | Comma-separated networks of your reverse proxies in CIDR form. The relay limits registrations by address |
| `LOG_LEVEL`       | `debug`, `info`, `warn` or `error`. The default is `info`.                                               |

Set `TRUSTED_PROXIES` when a reverse proxy is in front of the relay. Otherwise, all devices share the registration limit of the proxy address. The proxy must append the client address to `X-Forwarded-For`.

## Firebase alerts

Firebase has no webhooks. The [Firebase functions](firebase/README.md) forward the alerts of a project to an endpoint of a relay.

## Send pushes

The relay needs keys of Apple and Google to send pushes. Both platforms bind the keys to an app, so you also need an app build that you signed for them. Without keys, the relay sends events only to the desktop app.

For iOS, create an Apple Push Notifications service key in your Apple developer account:

| Variable                         | Value                                                                                                    |
| -------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `APNS_KEY` or `APNS_KEY_FILE`    | Text or path of the `.p8` file                                                                           |
| `APNS_KEY_ID` and `APNS_TEAM_ID` | Key ID and team ID                                                                                       |
| `APNS_TOPIC`                     | Bundle ID of your app                                                                                    |
| `APNS_ENVIRONMENT`               | `production` for App Store and TestFlight builds, which is the default. `sandbox` for development builds |

For Android, create a service account in the Firebase project of your app. It needs the `cloudmessaging.messages.create` permission. Set `FCM_SERVICE_ACCOUNT` to the text of its JSON key file, or `FCM_SERVICE_ACCOUNT_FILE` to the path.

## Privacy

The log contains device, endpoint, event and service IDs. It never contains credentials, endpoint URLs, push tokens, webhook bodies or titles.

The relay reads each webhook in memory to make the title of the notification. It stores no body and no title.

You can run more than one relay process with the same database. Each process counts the rate limits on its own.

## Use the relay in a server

Import `github.com/delinoio/mono/oss/delidev/relay`. `ConfigFromEnv` reads the settings and `Serve` runs the relay until its context is done. A server with an HTTP server of its own calls `Open`, serves `Handler`, calls `Run` for the background work and calls `CloseStreams` when it shuts down.

The [relay contract](../../docs/servers-delidev-relay-contract.md) defines the behavior.
