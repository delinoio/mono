# Instalación

Instale un único ejecutable que contiene el servidor, la consola web y la herramienta de línea de comandos. Puede usar un archivo comprimido para Linux, una imagen de contenedor o el código fuente.

Si tiene Docker pero no tiene un servidor PostgreSQL, use [Docker Compose](/es/guide/gateway/docker-compose) en su lugar. Así, la base de datos y la clave de instalación se crean automáticamente.

## Antes de empezar

Necesita:

- Un equipo Linux con un procesador `amd64` o `arm64`, o un sistema que pueda ejecutar contenedores Linux.
- Una base de datos PostgreSQL de uso exclusivo de la puerta de enlace y un rol de base de datos que pueda crear tablas en ella.
- `openssl` para crear la clave de instalación.

No necesita una cuenta de Delino.

## Instalar desde el archivo comprimido para Linux {#archive}

1. Abra la página de [versiones de Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) y seleccione una versión.
2. Descargue `delino-gateway-v<version>-linux-<arch>.tar.gz` para `amd64` o `arm64` y `SHA256SUMS` de la misma versión.
3. Verifique la descarga:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Extraiga el archivo e instale el ejecutable:

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Compruebe la instalación. El comando muestra la versión, por ejemplo, `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

El archivo comprimido también contiene `LICENSE`, `NOTICE` y `THIRD_PARTY_NOTICES`. Consérvelos si entrega el ejecutable a otras personas.

## Usar la imagen de contenedor

La imagen contiene el mismo ejecutable. Docker selecciona la arquitectura.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- El punto de entrada es `delino-gateway` y el comando predeterminado es `serve`.
- El contenedor escucha en el puerto 8080 de todas las interfaces porque la imagen establece `ADDR` en `:8080`.
- El proceso se ejecuta con el ID de usuario 65532. No necesita ningún volumen con permisos de escritura.

Especifique siempre una versión. Para cambiarla, siga el [procedimiento de actualización](/es/guide/gateway/backup-upgrade#upgrade).

## Compilar desde el código fuente {#build}

Use este procedimiento para un sistema que no disponga de una versión publicada, como macOS. Necesita Git, Go 1.26.1 o posterior, Node.js 24.8.0 o posterior y pnpm 10.34.10.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/gateway
go install -tags=gateway_console ./cmds/delino-gateway
```

Añada el directorio de ejecutables de Go a su `PATH`. El comando `go env GOPATH` muestra el directorio superior, y los ejecutables se encuentran en `bin`.

Sin `-tags=gateway_console`, el ejecutable solo contiene la API y la herramienta de línea de comandos. Su página web responde con el código de estado 503 y el texto `This Gateway build includes the API and CLI only.` Un ejecutable compilado desde el código fuente muestra la versión `dev`.

## Crear la clave de instalación {#master-key}

La puerta de enlace cifra su estado almacenado con una única clave, la clave de instalación. Créela una sola vez por instalación:

```sh
openssl rand -base64 32
```

Guarde el valor en un gestor de secretos y proporciónelo a cada proceso de la puerta de enlace mediante `MASTER_KEY`.

**Advertencia:** Si pierde la clave de instalación, nadie podrá leer el estado almacenado. La puerta de enlace no puede sustituir la clave de una instalación existente.

## Crear la cuenta del propietario {#bootstrap}

1. Proporcione la URL de la base de datos y la clave de instalación como variables de entorno desde su gestor de secretos. Para introducirlas manualmente en Bash:

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   La URL de la base de datos tiene el formato `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. Si la base de datos está en el mismo equipo y no usa TLS, use `sslmode=disable`.

2. Cree la cuenta del propietario. La contraseña debe tener entre 12 y 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   Si usa la imagen de contenedor, pase la contraseña a la misma imagen mediante una tubería:

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

El comando crea las tablas, la cuenta del propietario y una organización, un equipo y un espacio de trabajo, todos con el nombre `Default`. También muestra una sesión personal, que es una credencial. Los ejemplos la descartan.

Solo puede ejecutar `bootstrap` una vez por base de datos. Si lo ejecuta una segunda vez, el comando falla con el mensaje `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`.

## Iniciar el servidor

```sh
delino-gateway serve
```

Con la imagen de contenedor:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

El servidor escribe `gateway started` en la salida de error estándar. A continuación, abra `http://127.0.0.1:8080`. Se abre la página **Iniciar sesión en Delino Gateway**.

Desde el interior de un contenedor, `localhost` se refiere al propio contenedor. Use una dirección de base de datos a la que el contenedor pueda acceder.

De forma predeterminada, el servidor solo acepta conexiones desde el mismo equipo. Antes de permitir conexiones desde otros equipos, consulte [Despliegue](/es/guide/gateway/deployment).

## Pasos siguientes

- [Inicio rápido](/es/guide/gateway/quickstart) le guía para enviar la primera solicitud.
- [Referencia de ajustes](/es/guide/gateway/settings) enumera todas las variables de entorno.
