# Docker Compose

`delino-gateway init` genera una instalación completa para un solo host: PostgreSQL, la puerta de enlace y una clave de instalación aleatoria. Úselo si no tiene un servidor PostgreSQL.

## Antes de empezar

- Instale Docker con Compose 2 o posterior y Bash.
- [Instale el ejecutable](/es/guide/gateway/installation#archive) o use la imagen de contenedor como se muestra en la siguiente sección. Necesita la versión 0.3.0 o posterior.

## Crear la instalación {#create}

1. Genere los archivos. El comando crea el directorio `delino-gateway`:

   ```bash
   delino-gateway init delino-gateway
   cd delino-gateway
   ```

   Si no tiene el ejecutable, por ejemplo, en macOS, ejecute el mismo comando desde la imagen de contenedor:

   ```bash
   docker run --rm --network none -u "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
     ghcr.io/delinoio/mono/delino-gateway:v<version> init delino-gateway
   cd delino-gateway
   ```

2. Inicie los servicios y espere hasta que la puerta de enlace esté lista:

   ```bash
   docker compose up -d --wait
   curl --fail --silent --retry 30 --retry-delay 1 --retry-all-errors http://127.0.0.1:8080/readyz
   ```

3. Cree la cuenta del propietario una sola vez. La contraseña debe tener entre 12 y 1024 bytes.

   ```bash
   IFS= read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

4. Abra `http://127.0.0.1:8080` e inicie sesión.

Un agente de IA puede realizar los dos primeros pasos. No debe leer el archivo `.env`, y una persona debe introducir la contraseña.

## Archivos {#files}

| Archivo        | Contenido                                                                                                                      |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `compose.yaml` | PostgreSQL y la imagen de la puerta de enlace con la misma versión que el comando. La puerta de enlace escucha en `127.0.0.1`. |
| `.env`         | La clave de instalación aleatoria y la contraseña de la base de datos. Solo su usuario puede leerlo.                           |
| `.gitignore`   | Excluye `.env` de Git.                                                                                                         |

**Advertencia:** Guarde una copia de `.env` en un gestor de secretos, separada de las copias de seguridad de la base de datos. Si la pierde, nadie podrá volver a leer los datos almacenados.

`init` nunca reemplaza archivos. Si la instalación ya existe, el comando muestra una lista de sus archivos. Si solo existe uno de los archivos `compose.yaml` y `.env`, se detiene y le pide que restaure el otro. También se detiene si el directorio contiene otro proyecto de Compose o un archivo `.gitignore` que no excluye `.env`.

## Opciones {#options}

| Opción          | Valor predeterminado                 | Significado                                                                                               |
| --------------- | ------------------------------------ | --------------------------------------------------------------------------------------------------------- |
| `--image <ref>` | Imagen publicada de la misma versión | Imagen de la puerta de enlace. Si compiló el ejecutable a partir del código fuente, necesita esta opción. |
| `--port <port>` | `8080`                               | Puerto en `127.0.0.1`.                                                                                    |
| `--dry-run`     | Desactivado                          | Muestra los nombres de los archivos, la imagen y la dirección sin escribir nada.                          |
| `--json`        | Desactivado                          | Muestra el resultado en formato JSON. El resultado no contiene secretos.                                  |

## Administrar la instalación {#operate}

Ejecute estos comandos en el directorio que contiene `compose.yaml`.

- **Configuración:** Añada otros [ajustes](/es/guide/gateway/settings), como `REQUEST_TTL`, al mapa `environment` del servicio `gateway`. Después del primer inicio, no cambie `MASTER_KEY`, la contraseña de la base de datos ni el valor de `name` del proyecto.
- **Copia de seguridad:** Haga una copia de seguridad de la base de datos y guarde el archivo por separado de `.env`. Necesita ambos para recuperar los datos.

  ```bash
  docker compose exec -T postgres pg_dump -U delino_gateway -Fc delino_gateway > gateway.dump
  ```

- **Actualización:** Lea [Actualización](/es/guide/gateway/backup-upgrade#upgrade) y haga una copia de seguridad. A continuación, cambie la etiqueta de la imagen del servicio `gateway` y ejecute `docker compose up -d --wait`. No cambie la versión principal de PostgreSQL.
- **Acceso remoto:** El puerto de la puerta de enlace solo acepta conexiones desde el host. Coloque un [endpoint TLS](/es/guide/gateway/deployment#tls) delante de la puerta de enlace. PostgreSQL no tiene ningún puerto público.
- **Eliminación:** `docker compose down` conserva los datos. `docker compose down --volumes` elimina la base de datos de forma permanente.

## Próximos pasos

- [Inicio rápido](/es/guide/gateway/quickstart) explica cómo configurar un modelo simulado y enviar la primera solicitud. Empiece por la sección de la consola o de la CLI.
- [Proveedores y claves](/es/guide/gateway/providers) explica cómo conectar un proveedor real.
- [Grupos de sus propias cuentas](/es/guide/gateway/account-pools) explica cómo conectar sus suscripciones de IA.
- [Operar con un agente de IA](/es/guide/gateway/ai-agents) explica cómo dejar que un agente administre la instalación.
