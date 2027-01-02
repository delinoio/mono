# Protocolo y transportes

`byoa serve --stdio` presta servicio a una aplicación a través de la entrada estándar (stdin) y la salida estándar (stdout). Use el protocolo directamente cuando no utilice Tauri, por ejemplo, en Electron, en una extensión de un editor o en un programa escrito en otro lenguaje.

La versión del protocolo es `1.1`. `byoa` 0.2.6 y las versiones anteriores usan `1.0`. El nombre del paquete de mensajes es `delino.byoa.v1`. Las [definiciones de los mensajes](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1) son archivos de Protocol Buffers.

## Iniciar el servidor

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` permite ejecuciones en un directorio y sus subdirectorios. La ruta debe ser absoluta y el directorio debe existir. Repita la opción para añadir más directorios. Sin esta opción, no se puede iniciar ninguna ejecución.
- `--allow-auto-approve` permite ejecuciones con aprobación automática.
- `--allow-codex-persistent-rules` ofrece opciones para aprobar permanentemente prefijos de comandos de Codex.
- `--agent-path <agent>=<path>` selecciona el ejecutable de un agente.

Estos argumentos definen la política. Ningún mensaje puede cambiarlos. Nunca permita que código que no sea de confianza los seleccione.

`byoa` solo escribe mensajes en stdout. Envía el registro a stderr, con un objeto JSON por línea. Lea o descarte el contenido de stderr para evitar que se llene.

## Formato de los mensajes

- Cada mensaje es un objeto JSON en UTF-8 en una sola línea que termina con un salto de línea (LF). Usted escribe un `ClientMessage` y `byoa` escribe un `ServerMessage`.
- El JSON sigue el formato JSON estándar de Protocol Buffers: nombres de campo en lower camel case, valores de enumeración con sus nombres completos y marcas de tiempo como cadenas en formato RFC 3339.
- Se omiten los campos con un valor vacío o igual a cero. Los espacios en el JSON pueden variar, así que use un analizador de JSON.
- Cada línea puede tener como máximo 4 MiB. `byoa` responde a las líneas más largas con `ERROR_CODE_INVALID_REQUEST`.
- Ignore los campos, valores de enumeración y mensajes que no reconozca. Una versión menor posterior puede añadirlos.

## Solicitudes

Cada solicitud tiene un `id` que usted elige. Es único para la conexión y tiene un máximo de 128 bytes. Cada respuesta contiene el mismo valor en `requestId`. Las solicitudes pueden ejecutarse al mismo tiempo y sus respuestas pueden intercalarse.

Cada solicitud recibe exactamente un mensaje final: su respuesta o `error`. Solo `login` y `startRun` reciben mensajes de progreso antes del mensaje final.

| Solicitud          | Campos                                                                        | Progreso        | Mensaje final      |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | Ninguno         | `hello`            |
| `listAgents`       | Ninguno                                                                       | Ninguno         | `listAgents`       |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | Ninguno         | `logout`           |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | Ninguno         | `answerPermission` |
| `cancel`           | `targetId`                                                                    | Ninguno         | `cancel`           |

- `hello` debe ser la primera solicitud. `byoa` rechaza todas las solicitudes anteriores.
- `runId` y `targetId` corresponden al `id` de la solicitud `startRun` o `login`.
- Tras un `cancel`, la solicitud de destino termina con `ERROR_CODE_CANCELLED`, a menos que ya haya finalizado.
- `requestId` solo se omite en un error cuando `byoa` no ha podido usar el ID de la línea que usted envió.

## Ejemplo

Estas líneas inician una ejecución y autorizan un comando. `>` indica una línea que escribe usted y `<` indica una línea de `byoa`:

```text
> {"id":"1","hello":{"protocolVersion":{"major":1,"minor":0},"clientName":"my-app"}}
< {"requestId":"1","hello":{"protocolVersion":{"major":1,"minor":1},"byoaVersion":"0.3.2"}}
> {"id":"2","startRun":{"agent":"AGENT_CLAUDE_CODE","prompt":"Run the tests","workingDirectory":"/home/user/project","permissionMode":"PERMISSION_MODE_ASK"}}
< {"requestId":"2","runEvent":{"sequence":1,"time":"2026-12-25T03:34:19.862807Z","started":{"sessionId":"3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10","model":"claude-sonnet"}}}
< {"requestId":"2","runEvent":{"sequence":2,"time":"2026-12-25T03:34:19.863Z","messageChunk":{"textId":"m1#0","text":"I will run the tests."}}}
< {"requestId":"2","runEvent":{"sequence":3,"time":"2026-12-25T03:34:19.863060Z","permissionRequest":{"permissionRequestId":"1","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_PENDING","command":"npm test"},"options":[{"optionId":"allow","label":"Allow once","kind":"PERMISSION_OPTION_KIND_ALLOW_ONCE"},{"optionId":"reject","label":"Reject","kind":"PERMISSION_OPTION_KIND_REJECT_ONCE"}]}}}
> {"id":"3","answerPermission":{"runId":"2","permissionRequestId":"1","optionId":"allow"}}
< {"requestId":"2","runEvent":{"sequence":4,"time":"2026-12-25T03:34:21.759840Z","permissionResolved":{"permissionRequestId":"1","optionId":"allow"}}}
< {"requestId":"3","answerPermission":{}}
< {"requestId":"2","runEvent":{"sequence":5,"time":"2026-12-25T03:34:21.762122Z","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_COMPLETED","command":"npm test","output":"3 tests passed"}}}
< {"requestId":"2","run":{"outcome":"RUN_OUTCOME_COMPLETED"}}
```

## Estado de los agentes {#agent-status}

`listAgents` devuelve una entrada en `agents` por cada agente compatible, incluso si no está instalado:

| Campo            | Valores                                                                                                           |
| ---------------- | ----------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                           |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                            |
| `version`        | La versión instalada. Se omite cuando se desconoce.                                                               |
| `minimumVersion` | La versión más antigua que admite `byoa`.                                                                         |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                          |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` o `ACCOUNT_KIND_OTHER`), `displayName` y `planName`   |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. Se omite cuando el usuario inicia sesión en el propio agente. |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`              |

Un agente está listo cuando está instalado y tiene una sesión iniciada. `byoa` no envía ningún mensaje cuando cambia un estado. Vuelva a consultar el estado después de una acción del usuario.

Un mensaje `loginProgress` contiene uno de estos pasos. Cada paso nuevo sustituye al anterior:

- `browser` con `url` y `openedByAgent`. Abra la página, a menos que el agente ya la haya abierto.
- `deviceCode` con `verificationUrl`, `userCode` y, cuando el agente lo indique, `expireTime`.

## Eventos de ejecución

Cada `runEvent` tiene un número de secuencia `sequence`, que empieza en 1 y no se salta ningún número, una marca de tiempo `time` y uno de estos eventos:

| Evento               | Contenido                                                                                                           |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` y `model`. Es el primer evento de una ejecución que ha llegado al agente.                               |
| `messageChunk`       | `textId` y `text`. Concatene las partes con el mismo `textId`.                                                      |
| `reasoningChunk`     | `textId` y `text` del razonamiento.                                                                                 |
| `toolCall`           | El estado actual completo de una llamada a una herramienta. Sustituye al estado anterior con el mismo `toolCallId`. |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` y `options`. Envíe `answerPermission` con un `optionId`.                |
| `permissionResolved` | La solicitud se ha cerrado. Se omite `optionId` cuando se ha cerrado sin respuesta.                                 |

Un `toolCall` contiene `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` y `unifiedDiff`), `output` y `truncated`.

A partir del protocolo `1.1`, un `toolCall` de tipo `TOOL_KIND_EXECUTE` también puede tener `workingDirectory` y `workingDirectoryOutsideRun`. Los controladores de Grok Build, Antigravity CLI y OpenCode los establecen cuando el agente informa una ubicación. `workingDirectoryOutsideRun` es `true` cuando el directorio está fuera del directorio de la ejecución o `byoa` no puede resolverlo.

- `kind`: `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` o `TOOL_KIND_OTHER`
- `status`: `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` o `TOOL_CALL_STATUS_FAILED`

`permissionMode` debe ser `PERMISSION_MODE_ASK` o `PERMISSION_MODE_AUTO_APPROVE`. No hay ningún valor predeterminado.

El valor de `outcome` del mensaje final `run` es `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` o `RUN_OUTCOME_REJECTED`. Una ejecución fallida o cancelada termina con `error`. Este contiene un `code`, un `message` para desarrolladores y, cuando el agente lo indique, un `retryTime`. Consulte [todos los códigos de error](/es/guide/byoa/troubleshooting#error-codes).

## Procesos de los agentes

- Codex, Grok, Antigravity y OpenCode tienen un proceso para todas las sesiones de una conexión. OpenCode tiene un segundo proceso para la aprobación automática. Claude Code tiene un proceso por ejecución.
- `byoa` detiene los procesos que llevan 5 minutos sin actividad. La siguiente ejecución vuelve a iniciarlos.
- Cuando un proceso termina de forma inesperada, las demás ejecuciones e inicios de sesión activos de ese proceso terminan con `ERROR_CODE_AGENT_FAILED`.
- `listAgents` reinicia un proceso de agente inactivo para que detecte los inicios y cierres de sesión desde otro programa.

## Finalizar la conexión

Cierre stdin. A continuación, `byoa` cancela las ejecuciones y los inicios de sesión, detiene los agentes y finaliza en un máximo de 25 segundos. Esto también ocurre si su aplicación se cierra de forma inesperada.

Siga leyendo stdout mientras la conexión esté abierta. Si no lee su contenido y además envía muchas solicitudes, `byoa` se detiene al cabo de 30 segundos.

## Crear un transporte

`@delino/byoa-react` funciona con cualquier objeto que implemente `Transport`. Un transporte abre una conexión, envía los mensajes en orden y notifica el cierre de la conexión:

```ts
interface Transport {
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}
interface TransportHandlers {
  onMessage(message: ServerMessage): void;
  onClose(reason: TransportCloseReason): void;
}
interface TransportConnection {
  send(message: ClientMessage): Promise<void>;
  close(): Promise<void>;
}
```

- Si no se puede abrir la conexión, rechace `connect` con un `TransportError` y no llame a ningún controlador.
- Llame a `onClose` exactamente una vez por cada conexión abierta. No entregue ningún mensaje después.
- Rechace `send` cuando la conexión esté cerrada.

| `TransportCloseReason` | Cuándo usarlo                                           | Qué muestra `AgentSetup`  |
| ---------------------- | ------------------------------------------------------- | ------------------------- |
| `CommandNotFound`      | No se encuentra el ejecutable de `byoa`.                | **BYOA is not installed** |
| `StartFailed`          | `byoa` no se ha iniciado.                               | **BYOA stopped**          |
| `UnexpectedExit`       | La conexión ha terminado sin que usted la haya cerrado. | **BYOA stopped**          |
| `Closed`               | Su código ha llamado a `close`.                         | Nada                      |

### Ejemplo para Node.js

Instale los paquetes. La versión de `@bufbuild/protobuf` debe ser la misma que la de los paquetes de BYOA:

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

Este archivo, `transport.ts`, inicia `byoa` como proceso hijo:

```ts
import { spawn } from "node:child_process";
import { fromJsonString, toJsonString } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  TransportError,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";

export function createStdioTransport(
  command: string,
  allowedDirectories: string[],
): Transport {
  return {
    async connect(handlers) {
      const child = spawn(
        command,
        [
          "serve",
          "--stdio",
          ...allowedDirectories.flatMap((path) => ["--allow-dir", path]),
        ],
        { stdio: ["pipe", "pipe", "ignore"] },
      );
      await new Promise<void>((resolve, reject) => {
        child.once("spawn", resolve);
        child.once("error", (cause: NodeJS.ErrnoException) => {
          const reason =
            cause.code === "ENOENT"
              ? TransportCloseReason.CommandNotFound
              : TransportCloseReason.StartFailed;
          reject(new TransportError(reason, { cause }));
        });
      });

      let closed = false;
      const finish = (reason: TransportCloseReason) => {
        if (closed) return;
        closed = true;
        handlers.onClose(reason);
      };
      let rest = "";
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (text: string) => {
        const lines = (rest + text).split("\n");
        rest = lines.pop() ?? "";
        for (const line of lines) {
          if (closed) return;
          handlers.onMessage(
            fromJsonString(ServerMessageSchema, line, {
              ignoreUnknownFields: true,
            }),
          );
        }
      });
      // A write to an ended process fails. The event "close" reports the end.
      child.stdin.on("error", () => {});
      child.once("close", () => finish(TransportCloseReason.UnexpectedExit));

      return {
        async send(message) {
          if (closed) throw new TransportError(TransportCloseReason.Closed);
          child.stdin.write(`${toJsonString(ClientMessageSchema, message)}\n`);
        },
        async close() {
          finish(TransportCloseReason.Closed);
          child.stdin.end();
        },
      };
    },
  };
}
```

Este programa usa el transporte sin React. Imprime la respuesta de Codex y rechaza todas las solicitudes de permiso:

```ts
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Agent } from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionMode,
  PermissionOptionKind,
} from "@delino/byoa-protocol/v1/run_pb";
import { ClientMessageSchema, ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { createStdioTransport } from "./transport.ts";

type Request = MessageInitShape<typeof ClientMessageSchema>["request"];

const directory = process.cwd();
let next = 1;
const send = (request: Request) =>
  connection.send(create(ClientMessageSchema, { id: String(next++), request }));

const connection = await createStdioTransport("byoa", [directory]).connect({
  onClose: (reason) => console.error(`connection: ${reason}`),
  onMessage: ({ requestId, message }) => {
    if (message.case === "error") {
      console.error(ErrorCode[message.value.code], message.value.message);
      void connection.close();
    } else if (message.case === "run") {
      void connection.close();
    } else if (message.case === "runEvent") {
      const { event } = message.value;
      if (event.case === "messageChunk") {
        process.stdout.write(event.value.text);
      } else if (event.case === "permissionRequest") {
        const option = event.value.options.find(
          ({ kind }) => kind === PermissionOptionKind.REJECT_ONCE,
        );
        void send({
          case: "answerPermission",
          value: {
            runId: requestId,
            permissionRequestId: event.value.permissionRequestId,
            optionId: option?.optionId,
          },
        });
      }
    }
  },
});

await send({
  case: "hello",
  value: { protocolVersion: { major: 1, minor: 0 }, clientName: "example" },
});
await send({
  case: "startRun",
  value: {
    agent: Agent.CODEX,
    prompt: "Explain this repository",
    workingDirectory: directory,
    permissionMode: PermissionMode.ASK,
  },
});
```

Guárdelo como `run.ts` y ejecútelo con `node run.ts` en Node.js 24 o posterior.

En una aplicación con interfaz web, como Electron, mantenga este código en el proceso principal. El contenido web no debe seleccionar el comando ni los directorios.

## Pasos siguientes

- [Seguridad y datos](/es/guide/byoa/security) describe los límites entre su código y el contenido web.
- [Solución de problemas](/es/guide/byoa/troubleshooting) enumera los códigos de error.
