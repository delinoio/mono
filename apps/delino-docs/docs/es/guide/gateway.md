# Delino Gateway

Delino Gateway es una pasarela de IA autoalojada. Tus aplicaciones llaman a un único endpoint con una clave del espacio de trabajo y un alias de modelo. Puedes cambiar el modelo, el proveedor o las credenciales que hay detrás de un alias sin modificar tus aplicaciones.

**Delino Gateway es una versión preliminar de desarrollo.** Empieza con un proveedor simulado y lee la [guía para operadores](https://github.com/delinoio/mono/blob/main/oss/gateway/OPERATIONS.md) antes de habilitar un proveedor que te cobre.

## Instalar la pasarela

1. Abre las [versiones de Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).
2. Descarga `delino-gateway-v<version>-linux-<arch>.tar.gz` para `amd64` o `arm64`.
3. Compara el archivo con su entrada en `SHA256SUMS`.
4. Extrae el archivo comprimido y coloca `delino-gateway` en tu `PATH`.

El ejecutable incluye el servidor, la herramienta de línea de comandos y la consola web.

## Iniciar la pasarela

Necesitas una base de datos PostgreSQL dedicada y un rol de base de datos que pueda crear tablas.

1. Asigna a `DATABASE_URL` la URL de conexión de la base de datos.
2. Crea una clave de instalación con `openssl rand -base64 32` y asígnala a `MASTER_KEY`. Guarda la clave en un gestor de secretos. Si la pierdes, no podrás leer los datos almacenados.
3. Crea el propietario e inicia el servidor. La contraseña debe tener entre 12 y 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   delino-gateway serve
   ```

4. Abre `http://127.0.0.1:8080` e inicia sesión en la consola web.

Antes de permitir el acceso remoto, coloca un endpoint TLS delante de la pasarela.

## Enviar una solicitud de prueba

Este ejemplo usa un proveedor simulado, por lo que no necesita una cuenta de proveedor ni tiene coste. Necesita `curl` y `jq`.

1. En una segunda terminal, inicia sesión y guarda la sesión en variables de entorno:

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Añade el proveedor simulado, el alias `coding` y una clave del espacio de trabajo:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

3. Llama al alias a través del endpoint compatible con OpenAI:

   ```bash
   curl http://127.0.0.1:8080/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

La consola muestra la solicitud, el modelo seleccionado y los intentos con el proveedor.

## Conectar un proveedor

La pasarela acepta los formatos de solicitud nativos de OpenAI, Anthropic y Gemini. Para usar un proveedor real, registra su endpoint y su credencial, establece los límites de gasto y, a continuación, sustituye la ruta simulada del alias. La [configuración de proveedores](https://github.com/delinoio/mono/blob/main/oss/gateway/README.md#connect-an-authorized-provider) indica los comandos. Una llamada a un proveedor real puede generar cargos de ese proveedor.

## Usar Gateway Cloud

Delino Gateway Cloud es una versión preliminar alojada con dos modos:

- **Inferencia alojada:** Delino ejecuta la pasarela y tú proporcionas tus propias credenciales de proveedor.
- **Híbrido:** Tu instalación ejecuta las solicitudes y tú gestionas su política desde Gateway Cloud.

Pagas directamente al proveedor de modelos. Gateway Cloud no añade tarifas durante la versión preliminar. Consulta la [guía de Gateway Cloud](https://github.com/delinoio/mono/blob/main/oss/gateway/CLOUD.md) para configurarlo.
