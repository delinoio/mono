# Herramienta de línea de comandos

El comando `delino ownsand` permite crear y usar sandboxes desde un terminal, un script o un trabajo de CI.

## Instalación {#install}

1. Descargue el archivo para su sistema y `SHA256SUMS` de la [versión más reciente de la CLI de Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true).

   | Sistema | Archivos                                               |
   | ------- | ------------------------------------------------------ |
   | Linux   | `delino-linux-amd64`, `delino-linux-arm64`             |
   | macOS   | `delino-darwin-arm64`, `delino-darwin-amd64`           |
   | Windows | `delino-windows-amd64.exe`, `delino-windows-arm64.exe` |

2. Compare el hash del archivo con la entrada correspondiente en `SHA256SUMS`. En Linux, ejecute `sha256sum --check --ignore-missing SHA256SUMS`. En macOS, ejecute `shasum -a 256 <file>`.
3. Coloque el archivo en un directorio de su `PATH` con el nombre `delino`. En Linux y macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 delino-<system>-<architecture> /usr/local/bin/delino
   ```

4. Ejecute `delino ownsand help`. Se mostrará la lista de comandos.

El mismo archivo también contiene los comandos de [SandRun](/es/guide/sandrun/cli), [SandCrew](/es/guide/sandcrew) y [SandFlow](/es/guide/sandflow), así como comandos compartidos como `delino mcp`, `delino whoami` y `delino version`. La CLI no se actualiza automáticamente. Para actualizarla, instale el archivo más reciente.

## Iniciar sesión {#sign-in}

La CLI usa una [clave de API](/es/guide/ownsand/organizations#api-keys) de la organización o personal:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
delino ownsand device list
```

El último comando muestra los dispositivos de la organización. En PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
delino ownsand device list
```

Algunos comandos requieren un usuario con la sesión iniciada y rechazan las claves de API con el error `permission_denied`. En las tablas siguientes se indican con **usuario**. La CLI dispone del comando `delino login` para iniciar sesión, pero requiere los parámetros `DELINO_LOGTO_ENDPOINT` y `DELINO_LOGTO_APP_ID`, cuyos valores Delino no publica en esta versión. Use la consola para estas tareas.

## Comandos {#commands}

Todos los comandos admiten `--help`. Use los ID completos que muestran la CLI y la consola.

### Sandboxes y archivos

| Comando                                                 | Opciones                                                                                                      |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `delino ownsand sandbox create`                         | Consulte [Opciones de creación](/es/guide/ownsand/sandboxes#options). `--wait` (valor predeterminado: `true`) |
| `delino ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                                       |
| `delino ownsand sandbox get <sandbox-id>`               |                                                                                                               |
| `delino ownsand sandbox pause <sandbox-id>`             |                                                                                                               |
| `delino ownsand sandbox resume <sandbox-id>`            |                                                                                                               |
| `delino ownsand sandbox delete <sandbox-id>`            |                                                                                                               |
| `delino ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                                     |
| `delino ownsand file read <sandbox-id> <path>`          | `--to` (valor predeterminado: salida estándar)                                                                |
| `delino ownsand file write <sandbox-id> <path>`         | `--from` (valor predeterminado: entrada estándar), `--mode` (valor predeterminado: `0644`)                    |

La opción `--state` de `sandbox list` admite los valores `queued`, `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` o `unreachable`. En [Comandos y archivos](/es/guide/ownsand/commands-and-files) se explican `exec` y `file`.

### Grupos precalentados

| Comando                                     | Opciones                                                                                                                                                                       |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `delino ownsand pool create`                | `--name` (obligatoria), `--target-count` (de `0` a `50`, obligatoria) y [Opciones de creación](/es/guide/ownsand/sandboxes#options), excepto `--priority` y `--max-queue-wait` |
| `delino ownsand pool list`                  | `--page-size`, `--page-token`                                                                                                                                                  |
| `delino ownsand pool get <warm-pool-id>`    |                                                                                                                                                                                |
| `delino ownsand pool update <warm-pool-id>` | `--target-count`, `--idle-ttl`, `--max-ttl`, `--clear-max-ttl`, `--label`, `--clear-labels`                                                                                    |
| `delino ownsand pool delete <warm-pool-id>` |                                                                                                                                                                                |

### Instantáneas y plantillas

| Comando                                        | Opciones                                               |
| ---------------------------------------------- | ------------------------------------------------------ |
| `delino ownsand snapshot create <sandbox-id>`  |                                                        |
| `delino ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `delino ownsand snapshot get <snapshot-id>`    |                                                        |
| `delino ownsand snapshot export <snapshot-id>` |                                                        |
| `delino ownsand snapshot delete <snapshot-id>` |                                                        |
| `delino ownsand template create`               | `--snapshot` (obligatoria), `--name` (obligatoria)     |
| `delino ownsand template list`                 | `--page-size`, `--page-token`                          |
| `delino ownsand template delete <template-id>` |                                                        |

### Dispositivos

| Comando                                             | Acceso       | Opciones                                                                                                                                                   |
| --------------------------------------------------- | ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `delino ownsand device list`                        | Clave de API | `--state` (`online`, `offline` o `removed`), `--page-size`, `--page-token`                                                                                 |
| `delino ownsand device get <device-id>`             | Clave de API |                                                                                                                                                            |
| `delino ownsand device set-limits <device-id>`      | usuario      | `--vcpu`, `--memory` (MiB) y `--disk` (GiB) son obligatorias. `--vcpu-overcommit` (de 100 a 400 en incrementos de 25) conserva su valor actual si la omite |
| `delino ownsand device remove <device-id>`          | usuario      |                                                                                                                                                            |
| `delino ownsand enrollment-token create`            | usuario      | `--ttl` (valor predeterminado: `1h`, máximo: `24h`)                                                                                                        |
| `delino ownsand enrollment-token list`              | usuario      | `--page-size`, `--page-token`                                                                                                                              |
| `delino ownsand enrollment-token revoke <token-id>` | usuario      |                                                                                                                                                            |
| `delino ownsand agent-version get`                  | Clave de API |                                                                                                                                                            |
| `delino ownsand agent-version set`                  | usuario      | `--mode` (`follow-default`, `pin` o `hold`), `--version` (solo con `pin`)                                                                                  |

`device get --output json` muestra las comprobaciones del hipervisor de un dispositivo junto con sus detalles.

### Organización

Gestione los miembros del equipo en [Delino Console](https://console.delino.io), en **Configuración** → **Miembros**. Solo el propietario puede nombrar administradores o transferir la propiedad. Un administrador puede eliminar miembros ordinarios. El propietario administra todos los productos. En **Configuración** → **Permisos**, el propietario concede acceso a cada producto a los demás miembros, incluidos los administradores de la organización.

| Comando                                                        | Acceso       | Opciones                                                                                           |
| -------------------------------------------------------------- | ------------ | -------------------------------------------------------------------------------------------------- |
| `delino ownsand billing status`                                | Clave de API | Con una clave de API, no muestra el saldo ni el uso                                                |
| `delino ownsand org list`                                      | usuario      | `--page-size`, `--page-token`                                                                      |
| `delino ownsand org get`                                       | usuario      |                                                                                                    |
| `delino ownsand api-key create`                                | usuario      | `--name` (obligatoria). Solo claves de API de la organización (propietario o administrador)        |
| `delino ownsand api-key list`                                  | usuario      | `--page-size`, `--page-token`. Solo claves de API de la organización (propietario o administrador) |
| `delino ownsand api-key revoke <api-key-id>`                   | usuario      | Solo claves de API de la organización (propietario o administrador)                                |
| `delino login`, `delino logout`, `delino whoami`, `delino mcp` |              | Comandos compartidos de la CLI; consulte [Iniciar sesión](#sign-in)                                |

Los subcomandos `api-key` solo administran claves de API de la organización. Utilice la consola para administrar claves de API personales.

**Advertencia:** Los comandos `delete`, `remove` y `revoke` no solicitan confirmación.

## Opciones y variables globales {#global-flags}

| Opción                | Variable            | Valor predeterminado            | Significado                                                                                                                   |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | ninguno                         | Clave de API. No hay ninguna opción para especificarla                                                                        |
| `--org <id>`          | `OWNSAND_ORG`       | ninguno                         | ID de la organización                                                                                                         |
| `--output text\|json` |                     | `text`                          | Formato de salida                                                                                                             |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` o `relay`. Consulte [Conexión directa y retransmisión](/es/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | desactivada                     | Escribe líneas de diagnóstico en la salida de error estándar                                                                  |
| `--no-color`          | `NO_COLOR`          | color activado                  | Desactiva el color                                                                                                            |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Dirección de la API de OwnSand                                                                                                |

Una opción tiene prioridad sobre su variable. Las líneas de diagnóstico de `--verbose` no contienen credenciales, comandos, resultados ni contenido de archivos.

## Salida en scripts {#scripts}

- Con `--output json`, la CLI escribe un único objeto JSON. La excepción es `sandbox exec`, que [escribe un objeto JSON por línea](/es/guide/ownsand/commands-and-files#run-a-command) para cada evento, con el resultado (`exited`, `failed`, `sandbox_ended` o `data_path_error`) en la última línea. Los nombres de los campos tienen el formato `sandbox_id`, los estados tienen el formato `SANDBOX_STATE_RUNNING` y los números enteros grandes, como `memory_mib`, se representan como cadenas.
- Las listas contienen como máximo 50 entradas, o hasta 200 con `--page-size`. Si hay más, el JSON contiene el campo `next_page_token`. En formato de texto, la CLI muestra `More results: pass --page-token <token>`. Pase este valor a `--page-token`.
- Los resultados se envían a la salida estándar. Los mensajes y errores se envían a la salida de error estándar.

Este ejemplo elimina todos los sandboxes en ejecución con la etiqueta `owner=ci` que aparecen en la primera página de la lista:

```bash
delino ownsand sandbox list --state running --page-size 200 --output json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do delino ownsand sandbox delete "$id" </dev/null; done
```

### Código de salida

| Código | Significado                                                                    |
| ------ | ------------------------------------------------------------------------------ |
| `0`    | Operación correcta                                                             |
| `1`    | La operación falló. El mensaje de la salida de error estándar indica el motivo |
| `2`    | Comando u opción no válidos. La CLI no envió ninguna solicitud                 |
| `130`  | Usted pulsó Ctrl+C                                                             |

`sandbox exec` tiene [su propio código de salida](/es/guide/ownsand/commands-and-files#exit-status).

## Próximos pasos

- [Sandboxes](/es/guide/ownsand/sandboxes): opciones de creación y estados.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): mensajes de error.
