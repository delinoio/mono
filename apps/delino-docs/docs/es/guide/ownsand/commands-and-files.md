# Comandos y archivos

Un sandbox en ejecución se usa mediante comandos y operaciones con archivos. En esta página se muestra cómo hacerlo con la CLI. Con el [SDK de Go](/es/guide/ownsand/go-sdk) puede hacer lo mismo. La consola no muestra la salida de los comandos ni los archivos.

Los comandos requieren una [clave de API](/es/guide/ownsand/organizations#api-keys) en `OWNSAND_API_KEY` y el ID de la organización en `OWNSAND_ORG`.

## Ejecutar un comando {#run-a-command}

```sh
delino ownsand sandbox exec <sandbox-id> -- uname -a
```

Todo lo que va después de `--` es el programa y sus argumentos. La CLI escribe la salida del comando en su propia salida estándar y en su propio error estándar, y termina con el código de salida del comando.

Si el sandbox está en pausa, `sandbox exec` no falla. Lo indica en el error estándar y espera hasta que usted reanude el sandbox. Pulse Ctrl+C para dejar de esperar. Un comando que ya se está ejecutando cuando usted pausa el sandbox continúa después de reanudarlo, y es posible que la CLI no muestre ningún mensaje durante la pausa.

OwnSand no inicia un intérprete de comandos. Para usar tuberías, variables o más de un comando, inicie un intérprete de comandos por su cuenta:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'cd /root && ls -l | wc -l'
```

En un sandbox de Windows:

```sh
delino ownsand sandbox exec <sandbox-id> -- cmd /c "dir C:\ & whoami"
```

### Opciones

| Opción                 | Valor predeterminado                                  | Significado                                                                   |
| ---------------------- | ----------------------------------------------------- | ----------------------------------------------------------------------------- |
| `--env <name>=<value>` | ninguno                                               | Variable de entorno para el comando. Puede repetir la opción                  |
| `--cwd <directory>`    | Directorio del programa auxiliar del sistema invitado | Directorio de trabajo. En un sandbox de Linux, el valor predeterminado es `/` |
| `--timeout <duration>` | sin límite                                            | Detiene el comando una vez transcurrido este tiempo, por ejemplo, `10m`       |
| `--output json`        | `text`                                                | Escribe un objeto JSON por cada evento                                        |
| `--binary`             | desactivado                                           | Con `--output json`, escribe la salida en Base64                              |

Coloque las opciones antes del ID del sandbox o justo después de él, y antes de `--`.

Los valores de `--env` son visibles para otros usuarios de su equipo que puedan consultar la lista de procesos. Para usar un secreto, escriba un archivo con el modo `0600` en el sandbox y léalo desde el comando.

### Recursos que puede usar un comando

- **Usuario:** `root` en los sandboxes de Linux y macOS, y `LocalSystem` en los de Windows.
- **Entorno:** En un sandbox de Linux, `PATH` contiene los directorios habituales del sistema y `HOME` es `/root`. En una imagen cuyo asistente invitado proviene de la versión 0.4.3 del agente o de una anterior, `HOME` es `/`. En ese caso, use `--env HOME=/root` para los programas que guardan archivos en el directorio personal.
- **Entrada:** Los comandos no reciben entrada estándar ni disponen de un terminal. Los programas que hacen preguntas no funcionan. Use sus opciones de respuesta automática, como `apt-get install -y`.
- **Tamaño:** El comando, sus variables de entorno y su directorio de trabajo pueden ocupar en conjunto un máximo de 256 KiB. Si el script es más largo, escríbalo primero en un archivo.

### Comandos de larga duración

El comando se ejecuta en el dispositivo independientemente de la conexión. Si se interrumpe la conexión, la CLI vuelve a conectarse y continúa mostrando la salida.

- Ctrl+C solo cierra la CLI. El comando sigue ejecutándose en el sandbox. Para detenerlo, use `--timeout` o detenga su proceso con un segundo comando.
- La CLI no puede volver a conectarse a un comando que haya iniciado anteriormente. El SDK sí puede hacerlo.
- Cuando se agota el tiempo de espera, OwnSand solicita a los procesos de un sandbox de Linux o macOS que se detengan y fuerza su cierre 10 segundos después. En un sandbox de Windows, los finaliza de inmediato.
- El dispositivo conserva los últimos 8 MiB de la salida estándar y los últimos 8 MiB del error estándar por si se interrumpe la conexión. Si la salida que la CLI no llegó a recibir supera esa cantidad, muestra `warning: output was lost`. Si la salida es grande, escríbala en un archivo del sandbox y lea el archivo.

Para iniciar un proceso que siga ejecutándose una vez finalizado el comando, ejecútelo en segundo plano y redirija su salida a un archivo:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/sh -c 'nohup my-server > /var/log/my-server.log 2>&1 &'
```

### Estado de salida {#exit-status}

| Estado      | Significado                                                                                   |
| ----------- | --------------------------------------------------------------------------------------------- |
| `0` a `255` | Código de salida del comando                                                                  |
| `124`       | El comando se detuvo al agotarse el tiempo de espera                                          |
| `125`       | El sandbox finalizó antes que el comando                                                      |
| `127`       | No se pudo iniciar el comando, por ejemplo, porque el programa no existe                      |
| `128` + n   | La señal n finalizó el comando                                                                |
| `130`       | Usted pulsó Ctrl+C                                                                            |
| `255`       | Falló la conexión o se perdió parte de la salida. Es posible que el comando se haya ejecutado |

El propio comando puede usar esos mismos números. Para obtener un resultado inequívoco en un script, use la salida JSON.

### Salida JSON

```sh
delino ownsand sandbox exec --output json <sandbox-id> -- /bin/sh -c 'echo hello; exit 3'
```

```json
{"event":"started","exec_id":"<exec-id>"}
{"event":"stdout","exec_id":"<exec-id>","offset":0,"data":"hello\n"}
{"event":"exited","exec_id":"<exec-id>","exit_code":3,"timed_out":false,"transport":"peer-to-peer"}
```

La última línea contiene el resultado: `exited`, `failed`, `sandbox_ended` o `data_path_error`. Con `--output json`, el estado de salida es 0 para cada resultado completo, incluso si el comando falló. Lea `exit_code` en la última línea. El estado es 255 si falló la conexión o se perdió parte de la salida.

## Copiar archivos {#copy-files}

Copiar un archivo al sandbox:

```sh
delino ownsand file write <sandbox-id> /root/project.tar.gz --from project.tar.gz
```

Copiar un archivo desde el sandbox:

```sh
delino ownsand file read <sandbox-id> /root/result.json --to result.json
```

Sin `--from` ni `--to`, la CLI usa la entrada estándar y la salida estándar:

```sh
tar -cz src | delino ownsand file write <sandbox-id> /root/src.tar.gz
delino ownsand sandbox exec <sandbox-id> -- tar -xzf /root/src.tar.gz -C /root
```

No hay ningún comando para copiar directorios. Empaquete el directorio con `tar` como en este ejemplo.

Reglas:

- La ruta en el sandbox debe ser absoluta, por ejemplo, `/root/file` o `C:\work\file`.
- El directorio principal debe existir. Créelo primero con un comando.
- `file write` reemplaza el archivo existente. El contenido nuevo aparece de una sola vez al final de la transferencia, de modo que ningún programa lee un archivo parcial. Si la transferencia se interrumpe, se conserva el archivo anterior.
- `--mode` establece los permisos mediante un número octal. El valor predeterminado es `0644`. Para un secreto, use `--mode 0600`. Los sandboxes de Windows ignoran el modo.
- `file read` solo lee archivos normales. El sandbox crea primero una copia privada del archivo. Así, usted siempre obtiene una versión coherente, pero el sandbox necesita tanto espacio libre en disco como ocupa el archivo.
- `file read --to` reemplaza el archivo local solo cuando se completa la transferencia.

## Conexión directa y retransmisión {#transport}

La CLI intenta primero establecer una conexión directa y cifrada con el dispositivo. Si las redes no permiten establecerla en unos 10 segundos, la CLI usa el servicio de retransmisión de Delino. El servicio reenvía los datos sin almacenarlos, pero su uso [se cobra](/es/guide/accounts-billing/prices).

Puede cambiar este comportamiento con `--transport` o con la variable `OWNSAND_TRANSPORT`:

| Valor          | Efecto                                                                                         |
| -------------- | ---------------------------------------------------------------------------------------------- |
| `auto`         | Primero intenta la conexión directa y después usa la retransmisión. Es el valor predeterminado |
| `peer-to-peer` | Solo conexión directa. La operación falla si no es posible establecerla                        |
| `relay`        | Solo retransmisión                                                                             |

Para ver qué conexión usó un comando, añada `--verbose` o consulte `transport` en el resultado JSON. En [Redes](/es/guide/ownsand/networking) encontrará las reglas del cortafuegos para las conexiones directas.

## Próximos pasos

- [Herramienta de línea de comandos](/es/guide/ownsand/cli): todos los comandos y variables.
- [SDK de Go](/es/guide/ownsand/go-sdk): las mismas operaciones en un programa.
