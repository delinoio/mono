# SandRun

SandRun ejecuta trabajos de GitHub Actions, sesiones de agentes de programación y sesiones de desarrollo en los dispositivos de una organización de OwnSand. Cada trabajo o sesión recibe un sandbox nuevo. SandRun elimina el sandbox cuando termina el trabajo.

## Tipos de trabajo

| Trabajo                    | Cómo se inicia                                                                                 |
| -------------------------- | ---------------------------------------------------------------------------------------------- |
| Trabajos de GitHub Actions | Un trabajo del flujo de trabajo usa la etiqueta de un perfil de ejecutor.                      |
| Sesiones de agente         | Claude Code, Cursor o Devin solicita un ejecutor para una sesión.                              |
| Sesiones de desarrollo     | Un miembro o un agente de programación crea un sandbox para compilar y probar en otro sistema. |

Todo el trabajo espera en una única cola. Cuando un dispositivo tiene capacidad libre, SandRun inicia primero la solicitud con la prioridad más alta.

SandRun tiene estos límites en esta versión:

- Los ejecutores usan Linux o macOS. Los ejecutores de Windows no están disponibles.
- Los trabajos de GitHub Actions necesitan una organización de GitHub en github.com. No se admiten los repositorios de cuentas personales.
- Las sesiones de agente necesitan un plan del proveedor que incluya ejecutores autoalojados. Las sesiones de OpenAI Codex no están disponibles.

## Preparar una imagen de sandbox

La imagen base de Linux que compilas para OwnSand es demasiado pequeña para el trabajo de SandRun. Tus ejecutores necesitan una imagen con más software:

- **Trabajos de GitHub Actions y sesiones de agente:** Usa una distribución de Linux con un gestor de paquetes, `curl` o `wget`, `tar` y `sha256sum`. SandRun instala el programa del ejecutor cuando este se inicia.
- **Sesiones de desarrollo:** Instala las herramientas que tu proyecto necesita para compilar y probar.

Primero, [proporciona una imagen de Linux más grande](/es/guide/ownsand). Después, crea un sandbox, instala en él las herramientas, guarda un snapshot y crea una plantilla a partir del snapshot. Al crear un perfil de ejecutor, selecciona **Plantilla de OwnSand** como origen e introduce el ID de la plantilla.

## Configurar SandRun

1. [Añade un dispositivo a OwnSand](/es/guide/ownsand). En la consola de OwnSand, crea una clave en **Claves de API**.
2. Inicia sesión en la [consola de SandRun](https://sandrun.delino.io) y crea una organización.
3. Abre **Integraciones** y selecciona **Vincular OwnSand**. Introduce el ID de la organización de OwnSand y la clave de API.
4. En la misma página, selecciona **Conectar GitHub** para los trabajos de GitHub Actions o **Crear integración de agente** para las sesiones de agente. Las sesiones de desarrollo no necesitan ninguna de las dos.
5. Abre **Perfiles de ejecutor** y crea un perfil. El perfil establece el tipo de trabajo, el sistema operativo, los recursos y la prioridad.

## Ejecutar un trabajo de GitHub Actions

La etiqueta de un perfil es `sandrun-` seguido del nombre del perfil. Para un perfil con el nombre `linux-build`, usa esta etiqueta en el flujo de trabajo:

```yaml
jobs:
  build:
    runs-on: sandrun-linux-build
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Usa solo una etiqueta de SandRun en cada trabajo. Puedes añadir `self-hosted`, pero SandRun ignora un trabajo que tenga otras etiquetas.

## Usar una sesión de desarrollo

1. Crea un perfil de ejecutor para sesiones de desarrollo.
2. En la consola de SandRun, crea una clave personal en **Claves de API**. La clave solo funciona para sesiones de desarrollo.
3. Instala la [CLI de SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true) y proporciónale la clave:

   ```bash
   read -rs -p 'API key: ' SANDRUN_API_KEY
   export SANDRUN_API_KEY
   export SANDRUN_ORG=<organization-id>
   ```

4. Crea una sesión, copia en ella el directorio actual y ejecuta un comando:

   ```sh
   sandrun session profiles
   sandrun session create --wait 10m <profile-name>
   sandrun session sync <session-id>
   sandrun session exec <session-id> -- make test
   ```

5. Descarga los resultados que necesites y elimina la sesión:

   ```sh
   sandrun session download <session-id> <guest-path> <local-path>
   sandrun session delete <session-id>
   ```

## Conectar un agente de programación

La CLI de SandRun incluye un servidor MCP. Con él, un agente de programación en tu ordenador puede crear sesiones de desarrollo, copiar archivos y ejecutar comandos en otro sistema operativo. Inicia el agente desde un shell que tenga `SANDRUN_API_KEY` y añade este servidor a la configuración MCP del agente:

```json
{
  "mcpServers": {
    "sandrun": {
      "command": "sandrun",
      "args": ["mcp", "--org", "<organization-id>"]
    }
  }
}
```

El nombre y el formato del archivo de configuración dependen del agente.

## Costes

SandRun no te cobra en esta versión. OwnSand cobra sus [precios de uso](/es/guide/accounts-billing) habituales por los sandboxes que crea SandRun.
