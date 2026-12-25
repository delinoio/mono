# Inicio rápido

Este procedimiento inicia una puerta de enlace en tu equipo y envía una solicitud a través de un proveedor simulado. Un proveedor simulado devuelve una respuesta fija, por lo que no necesitas una cuenta de proveedor ni tienes que pagar nada.

## Antes de empezar

- [Instala](/es/guide/gateway/installation) `delino-gateway`.
- Instala `curl` y `jq`.
- Prepara una base de datos PostgreSQL vacía. Para una prueba, basta con un contenedor:

  ```sh
  docker run -d --name gateway-db -p 127.0.0.1:5432:5432 \
    -e POSTGRES_USER=gateway -e POSTGRES_HOST_AUTH_METHOD=trust postgres:18
  ```

  Esta base de datos acepta conexiones sin contraseña. Úsala solo para esta prueba.

Los comandos de esta página están escritos para Bash.

## Iniciar la puerta de enlace

1. En la primera terminal, establece la URL de la base de datos y una nueva clave de instalación:

   ```bash
   export DATABASE_URL='postgres://gateway@127.0.0.1:5432/gateway?sslmode=disable'
   export MASTER_KEY="$(openssl rand -base64 32)"
   ```

   Mantén abierta esta terminal. Si vuelves a iniciar la puerta de enlace con otra clave, no podrá leer la base de datos.

2. Crea la cuenta del propietario. Usa una contraseña de al menos 12 caracteres.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

3. Inicia el servidor:

   ```bash
   delino-gateway serve
   ```

   La terminal muestra `gateway started address=127.0.0.1:8080`.

## Configurar un modelo simulado en la consola

1. Abre `http://127.0.0.1:8080`. Inicia sesión con `owner@example.org` y tu contraseña. Se abrirá la página **Resumen**.
2. Abre **Proveedores** y selecciona **Añadir proveedor simulado**. Introduce el nombre `demo` y selecciona **Añadir proveedor simulado**.
3. Abre **Alias** y selecciona **Vincular alias**. Introduce los siguientes valores y selecciona **Vincular alias**:

   | Campo                            | Valor        |
   | -------------------------------- | ------------ |
   | **Nombre del alias**             | `coding`     |
   | **Nombre del proveedor**         | `demo`       |
   | **Modelo del proveedor**         | `demo-v1`    |
   | **Límite de contexto en tokens** | `8192`       |
   | **Este modelo es gratuito**      | Seleccionado |

4. Abre **Claves virtuales** y selecciona **Emitir clave virtual**. Introduce el nombre `local-demo` y selecciona **Emitir clave virtual**.
5. El cuadro de diálogo **Copia tu token ahora** muestra el token. Cópialo. La puerta de enlace no volverá a mostrarlo.

En la siguiente sección se realizan los mismos pasos con la herramienta de línea de comandos. Usa uno de los dos métodos.

## Configurar un modelo simulado con la CLI

1. En una segunda terminal, inicia sesión. Los comandos guardan la sesión en variables de entorno.

   ```bash
   read -rs -p 'Owner password: ' password
   session="$(printf '%s\n' "$password" | delino-gateway login owner@example.org --json)"
   export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
   export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
   unset password session
   ```

2. Añade el proveedor y el alias. Cada comando muestra el objeto guardado.

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway rpc provider.set --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway rpc alias.set --input -
   ```

3. Emite una clave virtual y guarda el token en una variable:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"local-demo"}' |
     delino-gateway rpc key.issue --input - --json | jq -er '.Token')"
   ```

   Si creaste la clave en la consola, usa este comando en su lugar y pega el token:

   ```bash
   read -rs -p 'Virtual key: ' virtual_key
   ```

## Enviar una solicitud

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

El proveedor simulado responde:

```json
{
  "id": "chatcmpl-mock",
  "object": "chat.completion",
  "model": "demo-v1",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Mock" },
      "finish_reason": "stop"
    }
  ]
}
```

El modelo de la respuesta es `demo-v1`, aunque la aplicación envió `coding`.

## Examinar la solicitud

En la consola, abre **Solicitudes** y selecciona la solicitud. La página muestra el alias, el modelo seleccionado, el estado y cada intento.

Con la CLI, muestra la lista de solicitudes:

```bash
delino-gateway rpc request.list
```

La solicitud también aparece en las métricas como tráfico simulado. La sección **Uso** permanece vacía porque la puerta de enlace no registra el uso ni el coste de las solicitudes simuladas.

## Cambiar el modelo sin modificar la aplicación

Vincula el mismo alias a otro modelo y vuelve a enviar la misma solicitud:

```bash
printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v2","Context":8192,"Free":true}]}' |
  delino-gateway rpc alias.set --input -
```

La respuesta ahora contiene `"model":"demo-v2"`.

## Limpieza

1. En la segunda terminal, revoca tus sesiones si quieres impedir que se utilicen antes de que caduquen. En la consola, selecciona **Cerrar sesión**. Las sesiones caducan al cabo de 12 horas.
2. Elimina las credenciales de la terminal:

   ```bash
   unset DELINO_GATEWAY_TOKEN DELINO_GATEWAY_WORKSPACE virtual_key
   ```

3. En la primera terminal, pulsa Ctrl+C para detener el servidor.
4. Si usaste la base de datos de prueba, elimínala:

   ```sh
   docker rm -f gateway-db
   ```

## Pasos siguientes

- [Proveedores y claves](/es/guide/gateway/providers) explica cómo conectar un proveedor real.
- [Conectar una aplicación](/es/guide/gateway/applications) muestra la configuración del SDK.
- [Conectar un agente de programación](/es/guide/gateway/applications#coding-agents) configura Claude Code, Codex u OpenCode.
- [Políticas y presupuestos](/es/guide/gateway/policies) explica cómo establecer límites antes de gastar dinero.
