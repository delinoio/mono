# Installation

Install one executable that contains the server, the web console and the command-line tool. You can install it from a Linux archive, a container image or the source code.

If you have Docker and no PostgreSQL server, use [Docker Compose](/guide/gateway/docker-compose) instead. It creates the database and the installation key for you.

## Before you start

You need:

- A Linux host with an `amd64` or `arm64` processor, or a system that can run Linux containers.
- A PostgreSQL database that only the gateway uses, and a database role that can create tables in it.
- `openssl` to create the installation key.

You do not need a Delino account.

## Install the Linux archive {#archive}

1. Open the [Delino Gateway releases](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) page and select a version.
2. Download `delino-gateway-v<version>-linux-<arch>.tar.gz` for `amd64` or `arm64`, and `SHA256SUMS` from the same release.
3. Check the download:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Extract the archive, and install the executable:

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Check the installation. The command prints the version, for example `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

The archive also contains `LICENSE`, `NOTICE` and `THIRD_PARTY_NOTICES`. Keep them if you pass the executable on to other people.

## Use the container image

The image contains the same executable. Docker selects the architecture.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- The entry point is `delino-gateway`, and the default command is `serve`.
- The container listens on port 8080 on all interfaces because the image sets `ADDR` to `:8080`.
- The process runs as user ID 65532. It does not need a writable volume.

Always specify a version. To change it, follow the [upgrade procedure](/guide/gateway/backup-upgrade#upgrade).

## Build from source {#build}

Use this procedure for a system without a release, such as macOS. You need Git, Go 1.26.1 or later, Node.js 24.8.0 or later and pnpm 10.34.10.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/gateway
go install -tags=gateway_console ./cmds/delino-gateway
```

Add the Go directory for executables to your `PATH`. `go env GOPATH` prints its parent directory, and the executables are in `bin`.

Without `-tags=gateway_console`, the executable contains only the API and the command-line tool. Its web page answers with status 503 and the text `This Gateway build includes the API and CLI only.` An executable built from source reports the version `dev`.

## Create the installation key {#master-key}

The gateway encrypts its stored state with a single key, the installation key. Create it once for each installation:

```sh
openssl rand -base64 32
```

Save the value in a secret manager and supply it to every gateway process as `MASTER_KEY`.

**Warning:** If you lose the installation key, nobody can read the stored state. The gateway cannot replace the key of an existing installation.

## Create the owner {#bootstrap}

1. Supply the database URL and the installation key as environment variables, from your secret manager. To enter them manually in Bash:

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   The database URL has the format `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. For a database on the same host without TLS, use `sslmode=disable`.

2. Create the owner. The password must be 12 to 1024 bytes long.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   With the container image, pipe the password to the same image:

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

The command creates the tables, the owner account, and an organization, a team and a workspace, each named `Default`. It also prints a personal session, which is a credential. The examples discard it.

You can run `bootstrap` only once for each database. If you run it again, it fails with `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`.

## Start the server

```sh
delino-gateway serve
```

With the container image:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

The server writes `gateway started` to standard error. Then open `http://127.0.0.1:8080`. The **Sign in to Delino Gateway** page opens.

Inside a container, `localhost` is the container itself. Use a database address that the container can reach.

By default, the server accepts connections only from the same host. Before you allow other hosts, read [Deployment](/guide/gateway/deployment).

## Next steps

- [Quickstart](/guide/gateway/quickstart) sends the first request.
- [Settings reference](/guide/gateway/settings) lists every environment variable.
