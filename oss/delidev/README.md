# DeliDev push relay

The push relay changes an event of a service, such as a Sentry issue or a Grafana alert, into a notification on the devices of a [DeliDev](../../apps/delidev/README.md) user. Delino will host a relay, and you can run your own. The relay is free and uses the Apache-2.0 license.

This version registers devices and manages their endpoints and subscriptions. It does not deliver events yet.

## Run the relay

You need the Go toolchain of the root `go.mod` and a PostgreSQL database that only the relay uses. Run these commands in a checkout of the repository:

```sh
export DATABASE_URL='postgres://user:password@127.0.0.1:5432/delidev'
go run ./oss/delidev/cmd/delidev-relay serve
```

The relay applies its migrations when it starts. It listens on `127.0.0.1:8080` and serves unencrypted HTTP/1.1 and HTTP/2. Put a reverse proxy with TLS in front of it. `GET /healthz` returns 200 when the database answers.

| Variable          | Purpose                                                                                                  |
| ----------------- | -------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`    | PostgreSQL URL. Required.                                                                                |
| `ADDR`            | Listen address. The default is `127.0.0.1:8080`.                                                         |
| `TRUSTED_PROXIES` | Comma-separated networks of your reverse proxies in CIDR form. The relay limits registrations by address |
| `LOG_LEVEL`       | `debug`, `info`, `warn` or `error`. The default is `info`.                                               |

Set `TRUSTED_PROXIES` when a reverse proxy is in front of the relay. Otherwise, all devices share the registration limit of the proxy address. The proxy must append the client address to `X-Forwarded-For`.

The log contains device, endpoint and service IDs. It never contains credentials, endpoint URLs or push tokens.

## Use the relay in a server

Import `github.com/delinoio/mono/oss/delidev/relay`. `Open` connects to the database, `Handler` returns the HTTP handler and `Run` does the background work.

The [relay contract](../../docs/servers-delidev-relay-contract.md) defines the behavior.
