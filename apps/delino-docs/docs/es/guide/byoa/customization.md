# Estilos y texto

Puede cambiar los colores y el texto de los componentes completos o crear su propio marcado a partir de componentes sin estilos.

## Colores y fuentes

`AgentSetup` y `RunView` siguen el modo claro u oscuro del sistema. Defina variables CSS en un elemento que los contenga para cambiar su aspecto:

```css
:root {
  --byoa-color-scheme: light;
  --byoa-color-accent: #0b6e4f;
  --byoa-color-accent-hover: #095c42;
  --byoa-color-accent-graphic: #0b6e4f;
  --byoa-radius: 6px;
  --byoa-font: "Inter", sans-serif;
}
```

| Variable                                                                       | Uso                                                                                        |
| ------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------ |
| `--byoa-color-scheme`                                                          | `light` o `dark`. El valor predeterminado `light dark` sigue la configuración del sistema. |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | Texto principal y secundario                                                               |
| `--byoa-color-surface`                                                         | Fondo                                                                                      |
| `--byoa-color-line`, `--byoa-color-border`                                     | Líneas entre secciones y bordes de los controles                                           |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | Botones secundarios                                                                        |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | Botones principales y su texto                                                             |
| `--byoa-color-accent-graphic`                                                  | Anillo de enfoque y botón de opción seleccionado                                           |
| `--byoa-color-selected`                                                        | Fila del agente seleccionado                                                               |
| `--byoa-color-success`                                                         | Líneas añadidas en un cambio                                                               |
| `--byoa-color-warning`                                                         | Borde de una solicitud de permiso                                                          |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | Botón de cierre de sesión, errores y líneas eliminadas                                     |
| `--byoa-font`, `--byoa-font-mono`                                              | Fuentes. La fuente de texto predeterminada es la de su aplicación.                         |
| `--byoa-radius`                                                                | Radio de las esquinas del contenedor exterior. El valor predeterminado es `12px`.          |

Para definir un color para el modo claro y otro para el oscuro, indique ambos valores: `--byoa-color-surface: light-dark(#fff, #111)`.

Todas las reglas del paquete están en la capa de cascada `byoa`. Las reglas de su aplicación que no están en ninguna capa tienen prioridad sin necesidad de usar `!important`. Si su aplicación usa capas, defina el orden:

```css
@layer byoa, app;
```

## Texto {#text}

El texto de los componentes está en inglés. Pase `messages` a `ByoaProvider` para sustituirlo en su totalidad o en parte. Algunas entradas son funciones:

```tsx
import {
  AgentSetup,
  AgentState,
  ByoaProvider,
  defaultMessages,
  type Messages,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

const german: Partial<Messages> = {
  setupTitle: "Agent auswählen",
  checkAgain: "Erneut prüfen",
  logIn: "Anmelden",
  agentStatus: (agent) => {
    switch (agent.state) {
      case AgentState.NotInstalled:
        return "Nicht installiert";
      case AgentState.LoggedOut:
        return "Nicht angemeldet";
      default:
        return defaultMessages.agentStatus(agent);
    }
  },
};

export function GermanSetup() {
  return (
    <ByoaProvider transport={transport} messages={german}>
      <AgentSetup />
    </ByoaProvider>
  );
}
```

El tipo `Messages` de TypeScript enumera todas las entradas. Mantenga el objeto `messages` fuera del componente.

Las etiquetas de las opciones de permiso, como **Allow once**, no están en `messages`. Proceden de `byoa` o del agente. Para traducirlas, renderice las opciones por su cuenta y elija un texto según el valor de `option.kind`: `ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` o `REJECT_ALWAYS`. Conserve la etiqueta original de `ALLOW_ALWAYS`, ya que puede describir lo que se permite.

## Componentes sin estilos

Los grupos `Agent`, `Login`, `Setup` y `Run` incluyen pequeños componentes con el comportamiento y los atributos de accesibilidad, pero sin estilos. Cada componente renderiza un solo elemento. Usted no necesita `styles.css` para usarlos.

```tsx
import { Agent, Login, Setup, useAgents } from "@delino/byoa-react";
import { useState } from "react";

export function AgentCards() {
  const { agents } = useAgents();
  const [selected, setSelected] = useState<number>();
  const problem = Setup.useCommandProblem();
  if (problem) {
    return (
      <p>
        {problem.title}. {problem.detail}
      </p>
    );
  }
  return (
    <Agent.List
      aria-label="Agents"
      className="cards"
      value={selected}
      onValueChange={setSelected}
    >
      {agents?.map((agent) => (
        <Agent.Root key={agent.agent} agent={agent} className="card">
          <label>
            <Agent.Radio /> <Agent.Name className="card-title" />
          </label>
          <Agent.Status />
          <Login.Trigger className="button" />
          <Login.Hint />
          <Login.DeviceCode />
          <Login.OpenPage className="button" />
          <Login.Cancel className="button" />
          <Login.LoginError />
          <Setup.InstallGuide>
            <Setup.Hint />
            <Setup.Command />
            <Setup.CopyCommand className="button" />
          </Setup.InstallGuide>
        </Agent.Root>
      ))}
      <Setup.Refresh className="button" />
    </Agent.List>
  );
}
```

Un componente no renderiza nada cuando no tiene ninguna función en el estado actual. Por ejemplo, `Login.DeviceCode` solo se muestra durante un inicio de sesión con código.

### Componentes

| Componente                                                      | Finalidad                                                                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | El grupo de botones de opción, con `value` y `onValueChange`. Asígnele un nombre.                                     |
| `Agent.Root`                                                    | Un agente. Los componentes de `Agent`, `Login` y `Setup` que contiene usan este agente.                               |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | La selección, el nombre y el estado del agente.                                                                       |
| `Login.Trigger`                                                 | Inicia el proceso de inicio de sesión. La propiedad `method` permite elegir un método.                                |
| `Login.Hint`, `Login.DeviceCode`                                | Lo que debe hacer el usuario en ese momento y el código.                                                              |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | Los controles de un inicio de sesión en curso.                                                                        |
| `Login.LoginError`                                              | El error del último inicio o cierre de sesión.                                                                        |
| `Login.Logout`, `Login.LogoutHint`                              | El cierre de sesión. Muestre la indicación antes de que el usuario pueda pulsar el botón.                             |
| `Login.CopyButton`                                              | Copia el valor de la propiedad `text`.                                                                                |
| `Setup.InstallGuide`                                            | Contiene el siguiente comando que se debe ejecutar en una terminal: instalar, actualizar o iniciar sesión.            |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | Las partes de la guía.                                                                                                |
| `Setup.Refresh`                                                 | Vuelve a consultar los agentes.                                                                                       |
| `Setup.useCommandProblem()`                                     | El título, el texto y el comando para un problema del propio `byoa`.                                                  |
| `Run.Root`                                                      | Contiene una ejecución. Requiere la propiedad `run`.                                                                  |
| `Run.Output`                                                    | Renderiza cada elemento con la función que usted le pasa como hijo.                                                   |
| `Run.Diff`                                                      | Un cambio en formato unificado. Cada línea tiene el atributo `data-line`: `added`, `removed`, `position` o `context`. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | Una solicitud de permiso, su título y una de sus opciones.                                                            |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | El estado, la explicación de una ejecución finalizada y el control para detenerla.                                    |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | La ejecución del `Run.Root` más cercano y el título de una llamada a una herramienta con rutas relativas.             |

### Ejecuciones que gestiona su aplicación

`Run.PermissionOptions`, `Run.CancelButton` y `Run.Diff` también funcionan sin `ByoaProvider` ni `useRun`, por ejemplo, para mostrar una ejecución de una sesión remota. En ese caso, su aplicación gestiona la conexión y los errores.

- `Run.PermissionOptions` muestra un botón por cada elemento de `options` y llama a `onAnswer` con el ID de la opción seleccionada. Todos los botones permanecen deshabilitados hasta que finaliza la promesa que devuelve `onAnswer`. Para usar su propio botón, pase `renderButton`.
- `Run.CancelButton` muestra sus elementos hijos como un botón mientras `status` es `Starting`, `Running` o `WaitingForPermission`, y llama a `onCancel` cuando el usuario lo selecciona.

### Cambiar el elemento

Cada componente acepta las propiedades habituales de su elemento y la propiedad `render`. El valor de `render` es un elemento o una función que recibe las propiedades:

```tsx
import { Login, Run } from "@delino/byoa-react";
import type { ButtonHTMLAttributes } from "react";

function Button(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button {...props} className="my-button" />;
}

export const LoginTrigger = () => <Login.Trigger render={<Button />} />;

export const StopButton = () => (
  <Run.Cancel
    onClick={(event) => {
      if (!window.confirm("Stop the agent?")) event.preventDefault();
    }}
  />
);
```

Las propiedades que usted define tienen prioridad y su controlador de eventos se ejecuta primero. Si este llama a `preventDefault()`, el componente no realiza su propia acción.

### Aplicar estilos según el estado

Los componentes tienen el atributo `data-state` para que usted pueda usar selectores CSS:

| Componentes                                                        | Valores de `data-state`                                                                                                             |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` tiene el atributo `data-selected` cuando está seleccionado. `Run.PermissionOption` tiene el atributo `data-kind`: `allow-once`, `allow-always`, `reject-once` o `reject-always`.

## Siguientes pasos

- [Hooks de React](/es/guide/byoa/react-hooks) proporcionan el mismo estado en forma de valores simples.
- [Ejecuciones y permisos](/es/guide/byoa/runs) describe lo que debe mostrar una solicitud de permiso.
