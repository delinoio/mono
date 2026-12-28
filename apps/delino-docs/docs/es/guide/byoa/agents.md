# Agentes compatibles

BYOA ejecuta cinco agentes de programación. En esta página se indica qué necesita cada agente, cómo inicia sesión el usuario, cuándo solicita permiso y qué condiciones del proveedor debe usted conocer.

## Resumen

| Agente          | Nombre en `byoa` | Programa   | Versión mínima | Inicio de sesión desde BYOA       | Cierre de sesión con BYOA |
| --------------- | ---------------- | ---------- | -------------- | --------------------------------- | ------------------------- |
| Codex           | `codex`          | `codex`    | 0.160.0        | Navegador o código de dispositivo | Sí                        |
| Claude Code     | `claude-code`    | `claude`   | 2.1.300        | Ninguno                           | No                        |
| Grok Build      | `grok`           | `grok`     | 1.0.116        | Código de dispositivo             | Sí                        |
| Antigravity CLI | `antigravity`    | `agy`      | 1.6.4          | Navegador                         | Sí                        |
| OpenCode        | `opencode`       | `opencode` | 1.19.0         | Ninguno                           | No                        |

Los cinco agentes admiten solicitudes de permiso y la continuación de sesiones. Si BYOA no puede leer la versión de un programa, no bloquea el agente.

BYOA utiliza la sesión existente del agente y no crea un perfil independiente. Por tanto, al iniciar sesión en BYOA, también se inicia sesión en la terminal, y viceversa.

## Instalación {#install}

BYOA nunca instala ni actualiza un agente. Estos son los comandos que los componentes de React muestran al usuario:

| Agente          | macOS y Linux                                                  | Windows (PowerShell)                                    | Actualización      |
| --------------- | -------------------------------------------------------------- | ------------------------------------------------------- | ------------------ |
| Codex           | `curl -fsSL https://chatgpt.com/codex/install.sh \| sh`        | `irm https://chatgpt.com/codex/install.ps1 \| iex`      | `codex update`     |
| Claude Code     | `curl -fsSL https://claude.ai/install.sh \| bash`              | `irm https://claude.ai/install.ps1 \| iex`              | `claude update`    |
| Grok Build      | `curl -fsSL https://x.ai/cli/install.sh \| bash`               | `irm https://x.ai/cli/install.ps1 \| iex`               | `grok update`      |
| Antigravity CLI | `curl -fsSL https://antigravity.google/cli/install.sh \| bash` | `irm https://antigravity.google/cli/install.ps1 \| iex` | `agy update`       |
| OpenCode        | `curl -fsSL https://opencode.ai/install \| bash`               | `npm install -g opencode-ai`                            | `opencode upgrade` |

## Cómo encuentra BYOA un agente {#search}

`byoa` utiliza el primer programa que encuentra, en este orden:

1. La ruta que usted selecciona con `--agent-path` o, en una aplicación de Tauri, con `agent_path`. La ruta seleccionada debe ser absoluta. Si no funciona, se considera que el agente no está instalado y `byoa` no busca en ninguna otra ubicación.
2. Los directorios de `PATH`. `byoa` ignora los programas del directorio actual.
3. Los directorios de instalación habituales. Una aplicación de escritorio en macOS no recibe el `PATH` del intérprete de comandos, por lo que este paso es importante en ese sistema.

Los directorios habituales son:

- En el directorio personal: `.local/bin`, `.grok/bin`, `.opencode/bin`, `.bun/bin`, `.volta/bin`, `.npm-global/bin`, `.local/share/mise/shims`, `.asdf/shims`, la versión predeterminada de fnm y las versiones instaladas de nvm, empezando por la más reciente.
- En macOS y Linux: `/opt/homebrew/bin`, `/usr/local/bin` y `/home/linuxbrew/.linuxbrew/bin`.
- En Windows: `%APPDATA%\npm`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` y `%LOCALAPPDATA%\agy\bin`.

## Cuándo solicita permiso un agente {#permissions}

El agente decide qué acciones requieren una solicitud de permiso. BYOA inicia cada agente en un modo que solicita permiso, incluso cuando la configuración del propio agente establece un modo automático. Aun así, cada agente realiza algunas acciones sin solicitar permiso, como leer un archivo.

| Agente          | Ejecución con solicitudes de permiso                                                                                                                                                                       | Ejecución con aprobación automática                                                                                                                   |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Codex           | Solicita permiso antes de cada comando que no reconoce como de solo lectura. Los comandos se ejecutan en el sandbox de Codex, que permite escribir en el directorio de trabajo y no tiene acceso a la red. | Nunca solicita permiso y tiene acceso completo sin el sandbox.                                                                                        |
| Claude Code     | Utiliza el modo de permisos `default`. Las reglas de permiso y denegación que usted haya configurado siguen vigentes.                                                                                      | Se mantiene en el mismo modo. BYOA responde a cada solicitud con **Allow once**. Las reglas de denegación que usted haya configurado siguen vigentes. |
| Grok Build      | Utiliza el modo de permisos `default`. Grok ejecuta una lista fija de comandos sin solicitar permiso, por ejemplo, `ls`, `git status`, `mkdir` y `touch`.                                                  | Se mantiene en el mismo modo y BYOA responde a cada solicitud.                                                                                        |
| Antigravity CLI | Utiliza el modo de sesión `default`.                                                                                                                                                                       | Se mantiene en el mismo modo y BYOA responde a cada solicitud.                                                                                        |
| OpenCode        | Solicita permiso antes de cada acción, excepto para las lecturas, las búsquedas y algunas herramientas internas. También solicita permiso para leer un archivo `.env`.                                     | Utiliza las reglas de OpenCode que usted haya definido y BYOA responde a las solicitudes restantes.                                                   |

En [Ejecuciones y permisos](/es/guide/byoa/runs) se describe cómo una aplicación muestra las solicitudes y responde a ellas.

## Diferencias entre los agentes

### Codex

- Una cuenta que utiliza una clave de API muestra `API key`. Un proveedor de modelos que no requiere iniciar sesión en OpenAI aparece como listo.
- Cuando se agota la cuota de uso del plan, el error puede incluir la hora a la que se restablece el límite.

### Claude Code

- Una sesión pertenece al directorio en el que se inició. Una ejecución en otro directorio no puede continuarla.
- Una respuesta «siempre» a una solicitud de permiso solo es válida para la ejecución actual. BYOA nunca modifica los archivos de configuración de Claude Code.
- Claude Code no puede hacer al usuario una pregunta con opciones de respuesta porque BYOA desactiva su herramienta `AskUserQuestion`.
- Cuando se alcanza un límite de uso, el error puede incluir la hora a la que se restablece.

### Grok Build

- Cuando se rechaza una acción, Grok finaliza su turno. La ejecución tiene entonces el resultado «rechazada».
- BYOA no puede distinguir entre un límite de uso y otro tipo de fallo. La ejecución falla con el error general del agente.

### Antigravity CLI

- El propio agente abre el navegador para iniciar sesión.
- BYOA no puede distinguir entre un límite de uso y otro tipo de fallo.

### OpenCode {#opencode}

- OpenCode siempre aparece como listo porque dispone de modelos que no requieren iniciar sesión. Añada otros proveedores con `opencode auth login`.
- En una ejecución con solicitudes de permiso, BYOA establece las reglas generales de permisos de OpenCode. Una acción que usted haya denegado en las reglas generales pasa a requerir una solicitud de permiso. Las reglas específicas de cada agente de OpenCode siguen vigentes.
- BYOA puede hacer que OpenCode 1 y OpenCode 2 soliciten permiso. Con cualquier otra versión principal, las ejecuciones con solicitudes de permiso fallan por incompatibilidad.
- Con OpenCode 2, BYOA añade sus reglas a la variable de entorno `OPENCODE_CONFIG_CONTENT`. Si el valor existente no es JSON válido, la ejecución falla. Con OpenCode 1, `byoa` 0.2.5 y las versiones anteriores sobrescriben la variable `OPENCODE_PERMISSION`. Las versiones posteriores añaden las reglas de BYOA a su valor, cambian `allow` por `ask` en él y hacen que la ejecución falle si el valor no es válido.
- BYOA no puede distinguir entre un límite de uso y otro tipo de fallo.

## Condiciones de los proveedores {#vendor-terms}

El usuario es quien tiene el contrato con el proveedor del agente, y toda aplicación que ejecute un agente debe cumplir las condiciones de ese proveedor. Lea las condiciones vigentes antes de publicar su aplicación. Esta sección es un resumen y no constituye asesoramiento legal.

### Claude Code

Anthropic publica sus reglas en [Aspectos legales y cumplimiento](https://code.claude.com/docs/en/legal-and-compliance). En el momento del lanzamiento de BYOA 0.1.0, incluían los siguientes puntos:

- Anthropic no permite que los desarrolladores externos ofrezcan el inicio de sesión de Claude.ai en sus aplicaciones, canalicen solicitudes a través de las credenciales de los planes de sus usuarios ni gestionen dichas credenciales. Por este motivo, BYOA no inicia, muestra ni completa el proceso de inicio de sesión de Claude. Muestra el comando `claude auth login` y el usuario lo ejecuta en una terminal.
- Los usuarios pueden iniciar sesión en el programa Claude Code sin modificar con su propia suscripción.
- Todo producto que preinstale o ejecute Claude Code debe aceptar las Condiciones Comerciales de Anthropic, no debe modificar el programa ni sus métodos de inicio de sesión y no debe pagar por el uso que hagan sus usuarios ni revenderlo. Cualquier excepción requiere un acuerdo con Anthropic.
- Puede indicar en texto sin formato que su producto ejecuta Claude Code. No utilice el nombre ni el logotipo como parte del nombre de su producto, función o empresa.

No cree su propio botón de inicio de sesión para Claude Code mediante BYOA.

### Antigravity CLI

La sección 6 de las [condiciones de Antigravity](https://antigravity.google/terms) prohíbe el uso de credenciales de Antigravity en software de terceros fuera del programa oficial. Permite una interfaz de usuario de terceros que ejecute el programa sin modificar a través de sus interfaces compatibles, por ejemplo, el protocolo Agent Client Protocol. BYOA utiliza este protocolo y el programa sin modificar.

### Otros agentes

Lea las condiciones de OpenAI, xAI, el proyecto OpenCode y el proveedor de modelos que haya configurado el usuario. BYOA siempre ejecuta el programa sin modificar y muestra los nombres de los agentes en texto sin formato, sin logotipos.

## Próximos pasos

- [Línea de comandos](/es/guide/byoa/command-line) explica cómo iniciar sesión en un agente y ejecutarlo.
- [Seguridad y datos](/es/guide/byoa/security) describe a qué puede acceder un agente.
