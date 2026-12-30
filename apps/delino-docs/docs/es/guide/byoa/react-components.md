# Componentes de React

El paquete `@delino/byoa-react` incluye dos componentes completos: `AgentSetup` muestra la lista de agentes y guía al usuario para que tenga un agente listo para usar, y `RunView` muestra una ejecución. Ambos necesitan `ByoaProvider`.

## Instalación

```sh
npm install @delino/byoa-react
```

El paquete necesita React 19 y no depende de Tauri. Usted debe proporcionarle una conexión, por ejemplo, `createTauriTransport()` de `@delino/byoa-tauri`.

Importe los estilos una sola vez:

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` abre una única conexión con `byoa` y la comparte con todos los componentes y hooks que contiene.

```tsx
import { ByoaProvider } from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { openUrl } from "@tauri-apps/plugin-opener";
import type { ReactNode } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "1.4.0" };
const openPage = (url: string) => void openUrl(url);

export function Agents({ children }: { children: ReactNode }) {
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      {children}
    </ByoaProvider>
  );
}
```

| Propiedad        | Tipo                    | Valor predeterminado | Función                                                                                                                                                    |
| ---------------- | ----------------------- | -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | Obligatoria          | La conexión con `byoa`. Un objeto nuevo cierra la conexión y abre otra, así que créelo fuera del componente.                                               |
| `client`         | `{ name?, version? }`   | Vacío                | El nombre y la versión de su aplicación para el registro de `byoa`. Un valor nuevo abre otra conexión.                                                     |
| `openUrl`        | `(url: string) => void` | `window.open`        | Abre una página de inicio de sesión. `window.open` no hace nada en una ventana de Tauri, así que configure esta propiedad en ese entorno.                  |
| `messages`       | `Partial<Messages>`     | Inglés               | Sustituye el [texto](/es/guide/byoa/customization#text).                                                                                                   |
| `platform`       | `Platform`              | La actual            | Selecciona los comandos de instalación: `Platform.MacOS`, `Platform.Linux` o `Platform.Windows`.                                                           |
| `installCommand` | `string`                | Ninguno              | Un comando que instala `byoa`. El componente de configuración lo muestra cuando falta `byoa`. Usted no lo necesita si distribuye `byoa` con su aplicación. |

`openUrl` solo recibe URL con el protocolo `https` y únicamente después de que el usuario pulse un botón.

## AgentSetup

`AgentSetup` muestra todos los agentes como botones de opción. El usuario solo puede seleccionar un agente que esté listo para usar. Para los demás agentes, se muestra el siguiente paso en la fila correspondiente, sin abrir un cuadro de diálogo.

```tsx
import { AgentId, AgentSetup } from "@delino/byoa-react";
import { useState } from "react";

function storedAgent(): AgentId | undefined {
  const value = Number(localStorage.getItem("agent"));
  return value in AgentId && value !== AgentId.UNSPECIFIED ? value : undefined;
}

export function AgentSettings() {
  const [agent, setAgent] = useState(storedAgent);
  return (
    <AgentSetup
      value={agent}
      onValueChange={(next) => {
        setAgent(next);
        localStorage.setItem("agent", String(next));
      }}
    />
  );
}
```

| Propiedad       | Tipo                       | Función                                                                   |
| --------------- | -------------------------- | ------------------------------------------------------------------------- |
| `value`         | `AgentId`                  | El agente seleccionado. Si se omite, el componente mantiene la selección. |
| `defaultValue`  | `AgentId`                  | La selección inicial cuando no se establece `value`.                      |
| `onValueChange` | `(agent: AgentId) => void` | Se llama cuando el usuario selecciona un agente.                          |
| `className`     | `string`                   | Una clase adicional para el elemento raíz.                                |

`AgentId` es una enumeración con los valores `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY` y `OPENCODE`. BYOA no guarda la selección. Cuando un agente seleccionado deja de estar listo para usar, `value` no cambia, pero el componente no muestra ningún botón seleccionado.

### Lo que ve el usuario

| Estado del agente         | Texto                                                    | Controles                                                                                                   |
| ------------------------- | -------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Listo                     | El plan y la cuenta, `Subscription`, `API key` o `Ready` | El botón de opción. **Log out** para Codex, Grok y Antigravity.                                             |
| No instalado              | Not installed                                            | **Set up** muestra el comando de instalación, **Copy** y **Check again**.                                   |
| Versión obsoleta          | Version 0.150.0 is too old. Update to 0.160.0 or later.  | **Update** muestra el comando de actualización.                                                             |
| Sesión cerrada            | Not logged in                                            | **Log in** inicia el proceso de inicio de sesión. Para Claude Code, muestra el comando `claude auth login`. |
| Inicio de sesión en curso | Waiting for your login                                   | **Open login page**, **Cancel** y, si se inicia sesión con un código, el código y **Copy code**.            |
| Desconocido               | The login state is unknown                               | Ninguno. **Check again**, en la parte superior de la lista, vuelve a consultar el estado.                   |

- **Log out** primero explica que la sesión también se cerrará en la terminal y en otras aplicaciones. El usuario debe confirmarlo o seleccionar **Keep me logged in**.
- El componente no se actualiza automáticamente cuando el usuario instala un agente o inicia sesión en él desde una terminal. El usuario debe seleccionar **Check again**.
- Cuando el propio `byoa` tiene un problema, el componente muestra el problema en lugar de la lista: **BYOA is not installed**, **BYOA needs an update** o **BYOA stopped**.

## RunView

`RunView` muestra una ejecución. No muestra nada antes de la primera ejecución. Su aplicación proporciona el campo de instrucciones e inicia la ejecución con el hook `useRun`.

```tsx
import { type AgentId, RunView, useRun } from "@delino/byoa-react";

export function Explain({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  return (
    <>
      <button
        type="button"
        onClick={() =>
          run.start({
            agent,
            prompt: "Explain this project",
            workingDirectory: directory,
          })
        }
      >
        Explain
      </button>
      <RunView run={run} />
    </>
  );
}
```

| Propiedad       | Tipo                          | Función                                                                                                        |
| --------------- | ----------------------------- | -------------------------------------------------------------------------------------------------------------- |
| `run`           | `RunResult`                   | El resultado de `useRun`.                                                                                      |
| `renderMessage` | `(text: string) => ReactNode` | Renderiza el texto del agente, por ejemplo, como Markdown. De forma predeterminada, muestra texto sin formato. |
| `className`     | `string`                      | Una clase adicional para el elemento raíz.                                                                     |

Muestra los siguientes elementos:

- El texto del agente y su razonamiento en una sección contraída titulada **Reasoning**.
- Cada llamada a una herramienta con su estado, sus cambios y su salida. Las rutas dentro del directorio de trabajo son relativas.
- Cada solicitud de permiso pendiente, con el comando o los archivos, los cambios, el motivo y las opciones que ofrece el agente. La solicitud desaparece cuando se responde.
- En las versiones del paquete posteriores a la 0.1.5, el directorio de trabajo de un comando cuando `byoa` lo informa, con una advertencia si está fuera del directorio de la ejecución.
- El estado de la ejecución, una explicación si la ejecución falla y el botón **Stop** mientras la ejecución está activa.

**Advertencia:** El texto de un agente no es de confianza. Puede incluir contenido de archivos y páginas web. Si usa `renderMessage` con Markdown, no permita HTML sin procesar o sanee el resultado.

## Accesibilidad

- Las teclas de dirección permiten desplazarse entre los agentes, ya que se usan botones de opción nativos.
- Los lectores de pantalla anuncian cada cambio de estado.
- Las solicitudes de permiso nuevas no desplazan el foco. Cuando desaparece un control que tiene el foco, este pasa a su fila o a la ejecución.
- Los estilos predeterminados ofrecen una relación de contraste del texto de al menos 4.5:1 tanto en modo claro como en modo oscuro.

## Próximos pasos

- [Hooks de React](/es/guide/byoa/react-hooks) proporcionan el mismo estado sin marcado.
- [Estilos y texto](/es/guide/byoa/customization) explica cómo cambiar la apariencia y el idioma.
