# Host a relay

This directory builds a container image of the [push relay](../README.md). Delino does not publish the image yet, so build it from a checkout of the repository. You need Docker with BuildKit and Compose.

## Before you start

- A host name with TLS. The app needs HTTPS, and Cloudflare and other services send webhooks only to a public address.
- A PostgreSQL database that only the relay uses. The Compose file starts one.
- For iOS and Android, your own push platform keys and an app build that you signed for them. The [relay guide](../README.md#send-pushes) lists the variables. The desktop app needs no keys.

Set the URL of your relay in the DeliDev app before you enable notifications for a connection.

## Start with Compose

1. Create `oss-servers/delidev/packaging/.env` with the settings. Keep this file private and do not commit it.

   ```sh
   POSTGRES_PASSWORD=<a long random password with letters and digits>
   TRUSTED_PROXIES=172.16.0.0/12
   ```

   When a proxy runs on the host, the relay sees its connections as coming from the Docker network's address. Docker usually selects a network in `172.16.0.0/12`. Set the network that your installation uses.

2. Start the relay from the repository root:

   ```sh
   docker compose -f oss-servers/delidev/packaging/compose.yaml up --build --detach --wait
   ```

3. Route the HTTPS traffic for your host name to `127.0.0.1:8080`. The proxy must append the client address to `X-Forwarded-For` and must not buffer responses. It must allow responses that last 14 minutes, because the desktop app keeps an event stream open. With Caddy:

   ```text
   relay.example.com {
     reverse_proxy 127.0.0.1:8080
   }
   ```

4. Check `https://relay.example.com/healthz`. It returns `ok`.

A proxy's access log can contain the path of each request, and a webhook's path contains the endpoint secret. Turn off the access log for `/v1/hooks/`, or remove the path from it.

## Build only the image

```sh
docker build -f oss-servers/delidev/packaging/Dockerfile --build-arg VERSION=0.1.0 -t delidev-relay .
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL delidev-relay
```

The image runs as the user `nonroot` and listens on port 8080. `docker build --platform` accepts `linux/amd64` and `linux/arm64`. The licenses are in `/usr/share/licenses/delidev-relay/`. Keep them when you distribute the image.

## Operate the relay

- **Update:** pull the repository and start Compose again. The relay applies its migrations when it starts. It cannot undo a migration, so back up the database first.
- **Back up:** the database holds the devices and endpoints. Without it, every user must register again and create new endpoints, because the relay stores only hashes of the secrets.
- **More than one process:** give each process the same `DATABASE_URL`. Do not use a connection pooler in transaction mode. Each process counts rate limits separately.
- **Move:** the webhook URLs contain the host name, so keep it when you move the relay to another server.

## Check the packaging

`oss-servers/delidev/packaging/check-image.sh` builds the image, starts it with a temporary database and checks its health, user and licenses.
