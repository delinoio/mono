# Comandos y archivos

Para interactuar con un sandbox en ejecución, se usan comandos y operaciones con archivos. En esta página se muestra cómo hacerlo con la CLI. El [SDK de Go](/es/guide/ownsand/go-sdk) ofrece las mismas funciones. La consola no muestra la salida de los comandos ni los archivos.

Los comandos requieren una [clave de API](/es/guide/ownsand/organizations#api-keys) en `OWNSAND_API_KEY` y el ID de la organización en `OWNSAND_ORG`.

## Ejecutar un comando {#run-a-command}

```sh
ownsand sandbox exec <sandbox-id> -- uname -a
```

Los argumentos después de `--` son el programa y sus argumentos. La CLI escribe la salida del comando en sus propios flujos de salida estándar y de error estándar, y termina con el código de salida del comando.

OwnSand no inicia un intérprete de comandos. Para usar tuberías, variables o más de un comando, inicia un intérprete de comandos por tu cuenta:

```sh
ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

En un sandbox de Windows:

```sh
ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Opciones

| Opción                 | Valor predeterminado                                  | Significado                                                                   |
| ---------------------- | ----------------------------------------------------- | ----------------------------------------------------------------------------- |
| `--env <name>=<value>` | ninguno                                               | Variable de entorno para el comando. Puedes repetir la opción                 |
| `--cwd <directory>`    | Directorio del programa auxiliar del sistema invitado | Directorio de trabajo. En un sandbox de Linux, el valor predeterminado es `/` |
| `--timeout <duration>` | sin límite                                            | Detiene el comando una vez transcurrido este tiempo, por ejemplo, `10m`       |
| `--format json`        | `text`                                                | Escribe un objeto JSON por cada evento                                        |
| `--binary`             | desactivado                                           | Con `--format json`, escribe la salida en Base64                              |

Coloca las opciones antes del ID del sandbox o justo después de él, y antes de `--`.

Los valores de `--env` son visibles para otros usuarios de tu equipo que puedan consultar la lista de procesos. Para usar un secreto, escribe un archivo con el modo `0600` en el sandbox y léelo desde el comando.

### Recursos que puede usar un comando

- **Usuario:** `root` en los sandboxes de Linux y macOS, y `LocalSystem` en los de Windows.
- **Entorno:** En un sandbox de Linux, `PATH` contiene los directorios habituales del sistema y `HOME` es `/`. Usa `--env HOME=/root` para los programas que guardan archivos en el directorio personal.
- **Entrada:** Los comandos no reciben entrada estándar ni disponen de un terminal. Los programas que hacen preguntas no funcionan. Usa sus opciones de respuesta automática, como `apt-get install -y`.
- **Tamaño:** El comando, sus variables de entorno y su directorio de trabajo pueden ocupar en conjunto un máximo de 256 KiB. Si el script es más largo, escríbelo primero en un archivo.

### Comandos de larga duración

El comando se ejecuta en el dispositivo independientemente de la conexión. Si se interrumpe la conexión, la CLI vuelve a conectarse y continúa mostrando la salida.

- Ctrl+C solo cierra la CLI. El comando sigue ejecutándose en el sandbox. Para detenerlo, usa `--timeout` o detén su proceso con un segundo comando.
- La CLI no puede volver a conectarse a un comando que haya iniciado anteriormente. El SDK sí puede hacerlo.
- Cuando se agota el tiempo de espera, OwnSand solicita a los procesos de un sandbox de Linux o macOS que se detengan y fuerza su cierre 10 segundos después. En un sandbox de Windows, los finaliza de inmediato.
- El dispositivo conserva los últimos 8 MiB de la salida estándar y los últimos 8 MiB del error estándar por si se interrumpe la conexión. Si se pierden más datos, la CLI muestra `warning: output was lost`. Si la salida es grande, escríbela en un archivo del sandbox y lee el archivo.

Para iniciar un proceso que siga ejecutándose una vez finalizado el comando, ejecútalo en segundo plano y redirige su salida a un archivo:

```sh
ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Estado de salida {#exit-status}

| Estado      | Significado                                                                                   |
| ----------- | --------------------------------------------------------------------------------------------- |
| `0` a `255` | Código de salida del comando                                                                  |
| `124`       | El comando se detuvo al agotarse el tiempo de espera                                          |
| `125`       | El sandbox finalizó antes que el comando                                                      |
| `127`       | No se pudo iniciar el comando, por ejemplo, porque el programa no existe                      |
| `128` + n   | La señal n finalizó el comando                                                                |
| `130`       | Pulsaste Ctrl+C                                                                               |
| `255`       | Falló la conexión o se perdió parte de la salida. Es posible que el comando se haya ejecutado |

El propio comando puede usar esos mismos números. Para obtener un resultado inequívoco en un script, usa la salida JSON.

### Salida JSON

```sh
ownsand sandbox exec --format json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

La última línea contiene el resultado: `exited`, `failed`, `sandbox_ended` o `data_path_error`. Con `--format json`, el estado de salida es 0 para cada resultado completo, incluso si el comando falló. Lee `exit_code` en la última línea. El estado es 255 si falló la conexión o se perdió parte de la salida.

## Copiar archivos {#copy-files}

Copiar un archivo al sandbox:

```sh
ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Copiar un archivo desde el sandbox:

```sh
ownsand file read <sandbox-id> /root/result.json --to result.json
```

Sin `--from` ni `--to`, la CLI usa la entrada estándar y la salida estándar:

```sh
tar -cz src | ownsand file write <sandbox-id> /root/src.tar.gz
ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

No hay ningún comando para copiar directorios. Empaqueta el directorio con `tar` como en este ejemplo.

Reglas:

- La ruta en el sandbox debe ser absoluta, por ejemplo, `/root/file` o `C:\work\file`.
- El directorio principal debe existir. Créalo primero con un comando.
- `file write` reemplaza el archivo existente. El contenido nuevo aparece de una sola vez al final de la transferencia, de modo que ningún programa lee un archivo parcial. Si la transferencia se interrumpe, se conserva el archivo anterior.
- `--mode` establece los permisos mediante un número octal. El valor predeterminado es `0644`. Para un secreto, usa `--mode 0600`. Los sandboxes de Windows ignoran el modo.
- `file read` solo lee archivos normales. El sandbox crea primero una copia privada del archivo, por lo que necesita tanto espacio libre en disco como ocupe el archivo. Así, siempre obtienes una versión coherente.
- `file read --to` reemplaza el archivo local solo cuando se completa la transferencia.

## Conexión directa y retransmisión {#transport}

La CLI intenta primero establecer una conexión directa y cifrada con el dispositivo. Si las redes no permiten establecerla en unos 10 segundos, la CLI usa el servicio de retransmisión de Delino. El servicio reenvía los datos sin almacenarlos, pero tiene un [coste](/es/guide/accounts-billing/prices).

Puedes cambiar este comportamiento con `--transport` o con la variable `OWNSAND_TRANSPORT`:

| Valor          | Efecto                                                                                         |
| -------------- | ---------------------------------------------------------------------------------------------- |
| `auto`         | Primero intenta la conexión directa y después usa la retransmisión. Es el valor predeterminado |
| `peer-to-peer` | Solo conexión directa. La operación falla si no es posible establecerla                        |
| `relay`        | Solo retransmisión                                                                             |

Para ver qué conexión usó un comando, añade `--verbose` o consulta `transport` en el resultado JSON. En [Redes](/es/guide/ownsand/networking) encontrarás las reglas del cortafuegos para las conexiones directas.

## Próximos pasos

- [Herramienta de línea de comandos](/es/guide/ownsand/cli): todos los comandos y variables.
- [SDK de Go](/es/guide/ownsand/go-sdk): las mismas operaciones en un programa.
