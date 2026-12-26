# Docker Compose

`delino-gateway init` writes a complete installation for one host: PostgreSQL, the gateway and a random installation key. Use it when you do not have a PostgreSQL server.

## Before you start

- Install Docker with Compose 2 or later, and Bash.
- [Install the executable](/guide/gateway/installation#archive), or use the container image as shown in the next section. You need version 0.3.0 or later.

## Create the installation {#create}

1. Write the files. The command creates the `delino-gateway` directory:

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   Without the executable, for example on macOS, run the same command from the container image:

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. Start the services, and wait until the gateway is ready:

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. Create the owner once. The password must be 12 to 1024 bytes long.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. Open `http://127.0.0.1:8080`, and sign in.

An AI agent can do the first two steps. It must not read the `.env` file, and a person must enter the password.

## Files {#files}

| File           | Content                                                                                                     |
| -------------- | ----------------------------------------------------------------------------------------------------------- |
| `compose.yaml` | PostgreSQL, and the gateway image with the same version as the command. The gateway listens on `127.0.0.1`. |
| `.env`         | The random installation key and the database password. Only your user can read it.                          |
| `.gitignore`   | Excludes `.env` from Git.                                                                                   |

**Warning:** Keep a copy of `.env` in a secret manager, separate from the database backups. If you lose it, nobody can read the stored data again.

`init` never replaces a file. If the installation exists, the command lists its files. If only one of `compose.yaml` and `.env` exists, it stops and asks you to restore the other file. It also stops if the directory contains another Compose project, or a `.gitignore` that does not exclude `.env`.

## Options {#options}

| Option          | Default                             | Meaning                                                                              |
| --------------- | ----------------------------------- | ------------------------------------------------------------------------------------ |
| `--image <ref>` | Published image of the same version | Gateway image. This option is required for an executable that you built from source. |
| `--port <port>` | `8080`                              | Port on `127.0.0.1`.                                                                 |
| `--dry-run`     | Off                                 | Shows the file names, the image and the address without writing anything.            |
| `--json`        | Off                                 | Prints the result as JSON. The result contains no secrets.                           |

## Operate the installation {#operate}

Run these commands in the directory that contains `compose.yaml`.

- **Settings:** Add other [settings](/guide/gateway/settings), such as `REQUEST_TTL`, to the `environment` map of the `gateway` service. After the first start, do not change `MASTER_KEY`, the database password or the project's `name`.
- **Backup:** Save the database, and keep the backup file separate from `.env`. You need both to recover.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **Upgrade:** Read [Upgrade](/guide/gateway/backup-upgrade#upgrade), and make a backup. Then change the image tag of the `gateway` service and run `docker compose up -d --wait`. Do not change the major version of PostgreSQL.
- **Remote access:** The gateway port accepts connections only from the host. Put a [TLS endpoint](/guide/gateway/deployment#tls) in front of it. PostgreSQL does not have a public port.
- **Removal:** `docker compose down` keeps the data. `docker compose down --volumes` deletes the database permanently.

## Next steps

- [Quickstart](/guide/gateway/quickstart) configures a mock model and sends the first request. Start at the console or CLI section.
- [Providers and keys](/guide/gateway/providers) connects a real provider.
- [Pools of your own accounts](/guide/gateway/account-pools) connects your AI subscriptions.
- [Operate with an AI agent](/guide/gateway/ai-agents) lets an agent manage the installation.
