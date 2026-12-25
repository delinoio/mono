# Herramienta de línea de comandos

`ownsand` permite crear y usar entornos aislados desde una terminal, un script o una tarea de CI.

## Instalación {#install}

1. Descarga el archivo para tu sistema y el archivo `SHA256SUMS` de la [versión más reciente de la CLI de OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true).

   | Sistema | Archivos                                                 |
   | ------- | -------------------------------------------------------- |
   | Linux   | `ownsand-linux-amd64`, `ownsand-linux-arm64`             |
   | macOS   | `ownsand-darwin-arm64`, `ownsand-darwin-amd64`           |
   | Windows | `ownsand-windows-amd64.exe`, `ownsand-windows-arm64.exe` |

2. Compara el hash del archivo con la entrada correspondiente en `SHA256SUMS`. En Linux, ejecuta `sha256sum --check --ignore-missing SHA256SUMS`. En macOS, ejecuta `shasum -a 256 <file>`.
3. Coloca el archivo en un directorio de tu `PATH` con el nombre `ownsand`. En Linux y macOS:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-<system>-<architecture> /usr/local/bin/ownsand
   ```

4. Ejecuta `ownsand help`. Se mostrará la lista de comandos.

La CLI no se actualiza automáticamente y no tiene ningún comando que muestre su versión. Para actualizarla, instala el archivo más reciente.

## Iniciar sesión {#sign-in}

La CLI usa una [clave de API](/es/guide/ownsand/organizations#api-keys) de la organización:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
ownsand device list
```

El último comando muestra los dispositivos de la organización. En PowerShell 7:

```powershell
$env:OWNSAND_API_KEY = Read-Host 'API key' -MaskInput
$env:OWNSAND_ORG = '<organization-id>'
ownsand device list
```

Algunos comandos requieren que una persona haya iniciado sesión y rechazan las claves de API con el error `permission_denied`. En las tablas siguientes se indican con **usuario**. La CLI dispone del comando `ownsand login` para iniciar sesión, pero requiere los parámetros `OWNSAND_LOGTO_ENDPOINT` y `OWNSAND_LOGTO_APP_ID`, cuyos valores Delino no publica en esta versión. Usa la consola para estas tareas.

## Comandos {#commands}

Todos los comandos aceptan `--help`. Los ID son los identificadores completos que muestran la CLI y la consola.

### Entornos aislados y archivos

| Comando                                          | Opciones                                                                                                      |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------- |
| `ownsand sandbox create`                         | Consulta [Opciones de creación](/es/guide/ownsand/sandboxes#options). `--wait` (valor predeterminado: `true`) |
| `ownsand sandbox list`                           | `--device`, `--state`, `--include-ended`, `--page-size`, `--page-token`                                       |
| `ownsand sandbox get <sandbox-id>`               |                                                                                                               |
| `ownsand sandbox pause <sandbox-id>`             |                                                                                                               |
| `ownsand sandbox resume <sandbox-id>`            |                                                                                                               |
| `ownsand sandbox delete <sandbox-id>`            |                                                                                                               |
| `ownsand sandbox exec <sandbox-id> -- <command>` | `--env`, `--cwd`, `--timeout`, `--binary`                                                                     |
| `ownsand file read <sandbox-id> <path>`          | `--to` (valor predeterminado: salida estándar)                                                                |
| `ownsand file write <sandbox-id> <path>`         | `--from` (valor predeterminado: entrada estándar), `--mode` (valor predeterminado: `0644`)                    |

La opción `--state` de `sandbox list` admite los valores `creating`, `running`, `paused`, `deleting`, `deleted`, `failed` o `unreachable`. En [Comandos y archivos](/es/guide/ownsand/commands-and-files) se explica cómo usar `exec` y `file`.

### Instantáneas y plantillas

| Comando                                 | Opciones                                               |
| --------------------------------------- | ------------------------------------------------------ |
| `ownsand snapshot create <sandbox-id>`  |                                                        |
| `ownsand snapshot list`                 | `--sandbox`, `--device`, `--page-size`, `--page-token` |
| `ownsand snapshot get <snapshot-id>`    |                                                        |
| `ownsand snapshot export <snapshot-id>` |                                                        |
| `ownsand snapshot delete <snapshot-id>` |                                                        |
| `ownsand template create`               | `--snapshot` (obligatoria), `--name` (obligatoria)     |
| `ownsand template list`                 | `--page-size`, `--page-token`                          |
| `ownsand template delete <template-id>` |                                                        |

### Dispositivos

| Comando                                      | Acceso       | Opciones                                                                                                                                                    |
| -------------------------------------------- | ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ownsand device list`                        | Clave de API | `--state` (`online`, `offline` o `removed`), `--page-size`, `--page-token`                                                                                  |
| `ownsand device get <device-id>`             | Clave de API |                                                                                                                                                             |
| `ownsand device set-limits <device-id>`      | usuario      | `--vcpu`, `--memory` (MiB) y `--disk` (GiB) son obligatorias. `--vcpu-overcommit` (de 100 a 400 en incrementos de 25) conserva su valor actual si la omites |
| `ownsand device remove <device-id>`          | usuario      |                                                                                                                                                             |
| `ownsand enrollment-token create`            | usuario      | `--ttl` (valor predeterminado: `1h`, máximo: `24h`)                                                                                                         |
| `ownsand enrollment-token list`              | usuario      | `--page-size`, `--page-token`                                                                                                                               |
| `ownsand enrollment-token revoke <token-id>` | usuario      |                                                                                                                                                             |
| `ownsand agent-version get`                  | Clave de API |                                                                                                                                                             |
| `ownsand agent-version set`                  | usuario      | `--mode` (`follow-default`, `pin` o `hold`), `--version` (solo con `pin`)                                                                                   |

`device get --format json` muestra las comprobaciones del hipervisor de un dispositivo y sus detalles.

### Organización

| Comando                                            | Acceso       | Opciones                                                      |
| -------------------------------------------------- | ------------ | ------------------------------------------------------------- |
| `ownsand billing status`                           | Clave de API | Con una clave de API, no muestra el saldo ni el uso           |
| `ownsand org list`                                 | usuario      | `--page-size`, `--page-token`                                 |
| `ownsand org create`                               | usuario      | `--name` (obligatoria)                                        |
| `ownsand org get`                                  | usuario      |                                                               |
| `ownsand org transfer <user-id>`                   | usuario      |                                                               |
| `ownsand org delete`                               | usuario      |                                                               |
| `ownsand member list`                              | usuario      | `--page-size`, `--page-token`                                 |
| `ownsand member invite`                            | usuario      | `--role` (`member` o `admin`, valor predeterminado: `member`) |
| `ownsand member invitations`                       | usuario      | `--page-size`, `--page-token`                                 |
| `ownsand member revoke-invitation <invitation-id>` | usuario      |                                                               |
| `ownsand member accept`                            | usuario      | `--secret-file` (valor predeterminado: entrada estándar)      |
| `ownsand member set-role <user-id>`                | usuario      | `--role` (obligatoria)                                        |
| `ownsand member remove <user-id>`                  | usuario      |                                                               |
| `ownsand api-key create`                           | usuario      | `--name` (obligatoria)                                        |
| `ownsand api-key list`                             | usuario      | `--page-size`, `--page-token`                                 |
| `ownsand api-key revoke <api-key-id>`              | usuario      |                                                               |
| `ownsand login`, `ownsand logout`                  |              | Consulta [Iniciar sesión](#sign-in)                           |

**Advertencia:** Los comandos `delete`, `remove` y `revoke` no piden confirmación.

## Opciones y variables globales {#global-flags}

| Opción                | Variable            | Valor predeterminado            | Descripción                                                                                                                   |
| --------------------- | ------------------- | ------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
|                       | `OWNSAND_API_KEY`   | ninguno                         | Clave de API. No tiene una opción correspondiente                                                                             |
| `--org <id>`          | `OWNSAND_ORG`       | ninguno                         | ID de la organización                                                                                                         |
| `--format text\|json` |                     | `text`                          | Formato de salida                                                                                                             |
| `--transport <mode>`  | `OWNSAND_TRANSPORT` | `auto`                          | `auto`, `peer-to-peer` o `relay`. Consulta [Conexión directa y retransmisión](/es/guide/ownsand/commands-and-files#transport) |
| `--verbose`           |                     | desactivada                     | Escribe líneas de diagnóstico en la salida de error estándar                                                                  |
| `--no-color`          | `NO_COLOR`          | color activado                  | Desactiva el color                                                                                                            |
| `--api-url <url>`     | `OWNSAND_API_URL`   | `https://ownsand.api.delino.io` | Dirección de la API de OwnSand                                                                                                |

Las opciones tienen prioridad sobre sus variables correspondientes. Las líneas de diagnóstico de `--verbose` no contienen credenciales, comandos, resultados ni contenido de archivos.

## Salida en scripts {#scripts}

- Con `--format json`, la CLI escribe un único objeto JSON. Los nombres de los campos tienen el formato `sandbox_id`, los estados tienen el formato `SANDBOX_STATE_RUNNING` y los enteros grandes, como `memory_mib`, se representan como cadenas.
- Las listas tienen un máximo de 50 entradas, o hasta 200 con `--page-size`. Si hay más, el JSON contiene el campo `next_page_token`. En formato de texto, la CLI muestra `More results: pass --page-token <token>`. Pasa este valor a `--page-token`.
- Los resultados se envían a la salida estándar. Los mensajes y errores se envían a la salida de error estándar.

Este ejemplo elimina todos los entornos aislados en ejecución con la etiqueta `owner=ci` que aparecen en la primera página de la lista:

```bash
ownsand sandbox list --state running --page-size 200 --format json |
  jq -r '.sandboxes[]? | select(.labels.owner == "ci") | .sandbox_id' |
  while read -r id; do ownsand sandbox delete "$id" </dev/null; done
```

### Código de salida

| Código | Significado                                                                    |
| ------ | ------------------------------------------------------------------------------ |
| `0`    | Operación completada correctamente                                             |
| `1`    | La operación falló. El mensaje de la salida de error estándar indica el motivo |
| `2`    | Comando u opción incorrectos. La CLI no envió ninguna solicitud                |
| `130`  | Pulsaste Ctrl+C                                                                |

`sandbox exec` tiene [su propio código de salida](/es/guide/ownsand/commands-and-files#exit-status).

## Siguientes pasos

- [Entornos aislados](/es/guide/ownsand/sandboxes): opciones de creación y estados.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): mensajes de error.
