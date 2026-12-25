# Instalación

Instala un único ejecutable que contiene el servidor, la consola web y la herramienta de línea de comandos. Puedes usar un archivo comprimido para Linux, una imagen de contenedor o el código fuente.

Si tienes Docker pero no tienes un servidor PostgreSQL, usa [Docker Compose](/es/guide/gateway/docker-compose) en su lugar. Crea la base de datos y la clave de instalación por ti.

## Antes de empezar

Necesitas:

- Un equipo Linux con un procesador `amd64` o `arm64`, o un sistema que pueda ejecutar contenedores Linux.
- Una base de datos PostgreSQL de uso exclusivo de la puerta de enlace y un rol de base de datos que pueda crear tablas en ella.
- `openssl` para crear la clave de instalación.

No necesitas una cuenta de Delino.

## Instalar desde el archivo comprimido para Linux {#archive}

1. Abre la página de [versiones de Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) y selecciona una versión.
2. Descarga `delino-gateway-v<version>-linux-<arch>.tar.gz` para `amd64` o `arm64` y `SHA256SUMS` de la misma versión.
3. Verifica la descarga:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Extrae el archivo e instala el ejecutable:

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Comprueba la instalación. El comando muestra la versión, por ejemplo, `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

El archivo comprimido también contiene `LICENSE`, `NOTICE` y `THIRD_PARTY_NOTICES`. Consérvalos si distribuyes el ejecutable a otras personas.

## Usar la imagen de contenedor

La imagen contiene el mismo ejecutable. Docker selecciona la arquitectura.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- El punto de entrada es `delino-gateway` y el comando predeterminado es `serve`.
- El contenedor escucha en el puerto 8080 de todas las interfaces porque la imagen establece `ADDR` en `:8080`.
- El proceso se ejecuta con el ID de usuario 65532. No necesita ningún volumen con permisos de escritura.

Especifica siempre una versión. Para cambiarla, sigue el [procedimiento de actualización](/es/guide/gateway/backup-upgrade#upgrade).

## Compilar desde el código fuente {#build}

Usa este procedimiento para un sistema que no disponga de una versión publicada, como macOS. Necesitas Git, Go 1.26.1 o posterior, Node.js 24 y pnpm 10.26.2.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Añade el directorio de ejecutables de Go a tu `PATH`. El comando `go env GOPATH` muestra el directorio superior; los ejecutables se encuentran en `bin`.

Sin `-tags=gateway_console`, el ejecutable solo contiene la API y la herramienta de línea de comandos. Su página web responde con el código de estado 503 y el texto `This Gateway build includes the API and CLI only.` Un ejecutable compilado desde el código fuente muestra la versión `dev`.

## Crear la clave de instalación {#master-key}

La puerta de enlace cifra su estado almacenado con una única clave, la clave de instalación. Créala una sola vez por instalación:

```sh
openssl rand -base64 32
```

Guarda el valor en un gestor de secretos y proporciónalo a cada proceso de la puerta de enlace mediante `MASTER_KEY`.

**Advertencia:** Si pierdes la clave de instalación, nadie podrá leer el estado almacenado. La puerta de enlace no puede sustituir la clave de una instalación existente.

## Crear la cuenta del propietario {#bootstrap}

1. Proporciona la URL de la base de datos y la clave de instalación como variables de entorno desde tu gestor de secretos. Para introducirlas manualmente en Bash:

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   La URL de la base de datos tiene el formato `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. Si la base de datos está en el mismo equipo y no usa TLS, usa `sslmode=disable`.

2. Crea la cuenta del propietario. La contraseña debe tener entre 12 y 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   Si usas la imagen de contenedor, envía la contraseña a la misma imagen mediante una canalización:

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

El comando crea las tablas, la cuenta del propietario y una organización, un equipo y un espacio de trabajo con el nombre `Default`. También muestra una sesión personal, que es una credencial. Los ejemplos la descartan.

Solo puedes ejecutar `bootstrap` una vez por base de datos. Si lo ejecutas una segunda vez, falla con el mensaje `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`.

## Iniciar el servidor

```sh
delino-gateway serve
```

Con la imagen de contenedor:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

El servidor escribe `gateway started` en la salida de error estándar. A continuación, abre `http://127.0.0.1:8080`. Se abre la página **Iniciar sesión en Delino Gateway**.

Desde el interior de un contenedor, `localhost` se refiere al propio contenedor. Usa una dirección de base de datos a la que el contenedor pueda acceder.

De forma predeterminada, el servidor solo acepta conexiones desde el mismo equipo. Antes de permitir conexiones desde otros equipos, consulta [Despliegue](/es/guide/gateway/deployment).

## Pasos siguientes

- [Inicio rápido](/es/guide/gateway/quickstart) te guía para enviar la primera solicitud.
- [Referencia de configuración](/es/guide/gateway/settings) enumera todas las variables de entorno.
