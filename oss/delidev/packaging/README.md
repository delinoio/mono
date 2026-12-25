# Host a relay

This directory builds a container image of the [push relay](../README.md). Delino does not publish the image yet, so build it from a checkout of the repository. You need Docker with BuildKit and Compose.

## Before you start

- A host name with TLS. The app needs HTTPS, and Cloudflare and other services send webhooks only to a public address.
- A PostgreSQL database that only the relay uses. The Compose file starts one.
- For iOS and Android, your own push platform keys and an app build that you signed for them. The [relay guide](../README.md#send-pushes) lists the variables. The desktop app needs no keys.

Set the URL of your relay in the DeliDev app before you enable notifications for a connection.

## Start with Compose

1. Create `oss/delidev/packaging/.env` with the settings. Keep this file private and do not commit it.

   ```sh
   POSTGRES_PASSWORD=<a long random password with letters and digits>
   TRUSTED_PROXIES=172.16.0.0/12
   ```

   The relay sees the connections of a proxy on the host with the address of the Docker network. Docker usually selects a network in `172.16.0.0/12`. Set the network of your installation.

2. Start the relay from the repository root:

   ```sh
   docker compose -f oss/delidev/packaging/compose.yaml up --build --detach --wait
   ```

3. Send the HTTPS traffic of your host name to `127.0.0.1:8080`. The proxy must append the client address to `X-Forwarded-For` and must not buffer responses. It must allow a response that lasts 14 minutes, because the desktop app keeps an event stream open. With Caddy:

   ```text
   relay.example.com {
     reverse_proxy 127.0.0.1:8080
   }
   ```

4. Check `https://relay.example.com/healthz`. It returns `ok`.

The access log of a proxy can contain the path of each request, and the path of a webhook contains the endpoint secret. Turn off the access log for `/v1/hooks/`, or remove the path from it.

## Build only the image

```sh
docker build -f oss/delidev/packaging/Dockerfile --build-arg VERSION=0.1.0 -t delidev-relay .
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL delidev-relay
```

The image runs as the user `nonroot` and listens on port 8080. `docker build --platform` accepts `linux/amd64` and `linux/arm64`. The licenses are in `/usr/share/licenses/delidev-relay/`. Keep them when you distribute the image.

## Operate the relay

- **Update:** pull the repository and start Compose again. The relay applies its migrations when it starts. It has no way to undo a migration, so back up the database first.
- **Back up:** the database has the devices and the endpoints. Without it, every user must register again and create new endpoints, because the relay stores only hashes of the secrets.
- **More than one process:** give each process the same `DATABASE_URL`. Do not use a connection pooler in transaction mode. Each process counts the rate limits on its own.
- **Move:** the webhook URLs contain the host name, so keep it when you move the relay to another server.

## Check the packaging

`oss/delidev/packaging/check-image.sh` builds the image, starts it with a temporary database and checks its health, its user and its licenses.
