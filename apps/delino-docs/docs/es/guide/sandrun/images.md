# Imágenes de los ejecutores

Un ejecutor se inicia a partir de una imagen de OwnSand. La imagen debe contener las herramientas necesarias para el trabajo, porque cada ejecutor se inicia como un nuevo entorno aislado y SandRun lo elimina al finalizar el trabajo.

Un perfil de ejecutor tiene dos orígenes posibles:

- **Imagen base de OwnSand del sistema operativo invitado:** la imagen que instalaste en los dispositivos.
- **Plantilla de OwnSand:** el disco guardado de un entorno aislado en el que instalaste tus herramientas.

La imagen base de Linux que creas para OwnSand solo contiene BusyBox. Es suficiente para probar las sesiones de desarrollo, pero no para los trabajos de GitHub Actions, las sesiones de agentes ni las compilaciones habituales. Primero, [proporciona una imagen de Linux más completa](/es/guide/ownsand/larger-linux-image), por ejemplo, una de Debian o Ubuntu. Después, añade tus herramientas mediante una plantilla.

## Requisitos para cada tipo de trabajo

Todos los ejecutores necesitan acceso a Internet. SandRun crea todos los entornos aislados con acceso saliente a la red.

| Trabajo                    | La imagen debe contener                                                                                                                                                 | SandRun instala si falta                            |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------- |
| Trabajos de GitHub Actions | `/bin/sh`, `curl` o `wget`, `tar` con gzip, `sha256sum` o `shasum`. En Linux: una distribución compatible con el ejecutor de GitHub Actions, con su gestor de paquetes. | Ejecutor de GitHub Actions en `/opt/actions-runner` |
| Cursor                     | `/bin/sh`, `curl`, `bash`                                                                                                                                               | CLI de Cursor (`agent`)                             |
| Devin                      | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                        | CLI de Devin (`devin`)                              |
| Sesiones de desarrollo     | `/bin/sh`, `tar`, `xargs` y las herramientas de tu proyecto                                                                                                             | Nada                                                |

- Si la imagen ya contiene el ejecutor de GitHub Actions en `/opt/actions-runner`, SandRun lo utiliza. Lo mismo ocurre con `agent` y `devin` si se encuentran en el `PATH` o en `~/.local/bin`.
- SandRun instala estos programas cada vez que se inicia un ejecutor. Si la imagen ya los contiene, los ejecutores se inician más rápido y no dependen de la descarga.
- Un agente solo necesita `curl` y `bash` cuando SandRun debe instalar su programa. Los instaladores de los proveedores también utilizan comandos habituales como `tar`, `mktemp` y `sha256sum`.
- Cursor no necesita `git` para iniciarse, pero su agente necesita `git` para clonar un repositorio.
- Para GitHub Actions, GitHub admite, entre otras, las siguientes distribuciones de Linux: Debian 10, Ubuntu 20.04, Fedora 29 y Red Hat Enterprise Linux 8, o versiones posteriores. Alpine Linux no figura en la lista.

## Propiedades de un ejecutor

- Los comandos, los trabajos y las sesiones se ejecutan como `root` en los sistemas invitados Linux y macOS. Algunas herramientas, como Homebrew, no permiten la ejecución como `root`. Utiliza otro usuario para ejecutarlas en tus scripts.
- Un sistema invitado Linux no tiene un gestor de servicios como `systemd`. Los servicios que instales no se iniciarán por sí solos. Inícialos en el trabajo o la sesión.
- SandRun no instala ni inicia Docker. Los trabajos en contenedores, los contenedores de servicios y las acciones de Docker de GitHub Actions necesitan Docker, así que no los utilices a menos que los hayas probado con tu imagen.
- La arquitectura de la imagen debe coincidir con la del dispositivo. Una plantilla `amd64` no funciona en un dispositivo `arm64`.

## Crear una plantilla

Necesitas la [CLI de OwnSand](/es/guide/ownsand) o la consola de OwnSand, y una clave de API de OwnSand. Los comandos utilizan una imagen base de Debian o Ubuntu.

1. Crea un entorno aislado. Utiliza el disco más pequeño que cubra tus necesidades, porque un perfil de ejecutor no puede utilizar un disco más pequeño que el de la plantilla.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Instala las herramientas. Este ejemplo añade las herramientas para los agentes y las compilaciones de C o C++.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Opcional: Instala el programa de un agente para que los ejecutores se inicien más rápido. Este ejemplo instala la CLI de Cursor.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsS https://cursor.com/install | bash'
   ```

4. Guarda una instantánea y copia su ID. Repite el segundo comando hasta que el estado sea `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Si tienes más de un dispositivo para este trabajo, exporta la instantánea. Si no la exportas, solo el dispositivo que contiene la instantánea podrá iniciar ejecutores a partir de ella.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand cobra por el almacenamiento de las instantáneas exportadas. Una instantánea exportada funciona en dispositivos con el mismo sistema operativo y la misma arquitectura.

6. Crea la plantilla y copia el ID que aparece en la salida:

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Elimina el entorno aislado:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. En la consola de SandRun, crea o edita un perfil de ejecutor. Selecciona **Plantilla de OwnSand** en **Origen** e introduce el **ID de plantilla**.

Cuando el vínculo está activo, SandRun comprueba la plantilla al guardar el perfil. Rechaza las plantillas que no existen o que tienen un sistema invitado diferente.

**Advertencia:** Todo el contenido de la plantilla está disponible para cada trabajo o sesión que la utilice. No guardes en ella credenciales de larga duración. Si una herramienta necesita una credencial, utiliza una con los permisos mínimos necesarios.

## Plantillas de macOS

- Primero, crea la imagen base de macOS en el Mac. La [guía de OwnSand](/es/guide/ownsand) explica cómo hacerlo.
- Un Mac puede ejecutar como máximo dos entornos aislados de macOS al mismo tiempo. Este límite lo impone Apple e incluye los entornos aislados que no haya creado SandRun.
- OwnSand ejecuta como máximo un entorno aislado del mismo origen de macOS a la vez. Todos los entornos aislados y las plantillas que hayas creado a partir del mismo entorno aislado de macOS tienen el mismo origen. Por tanto, un perfil con una plantilla de macOS solo permite ejecutar un ejecutor a la vez, incluso si tienes más de un Mac.
- Elimina el entorno aislado de origen después de crear la plantilla. Mientras exista, no se podrá iniciar ningún ejecutor a partir de la plantilla.

Para ejecutar dos ejecutores de macOS al mismo tiempo, utiliza la imagen base como origen o crea una segunda plantilla a partir de otro entorno aislado y utilízala en un segundo perfil.

## Actualizar una imagen

1. Crea un entorno aislado a partir de la plantilla actual con `ownsand sandbox create --template <template-id>`.
2. Actualiza las herramientas, guarda una nueva instantánea y crea una nueva plantilla.
3. Cambia el **ID de plantilla** en el perfil de ejecutor.

Los ejecutores que ya se hayan iniciado conservarán la imagen anterior. Los nuevos ejecutores utilizarán la nueva. Cuando termine el último ejecutor que utilice la imagen anterior, elimina la plantilla anterior y su instantánea en OwnSand.

## Probar una imagen

SandRun elimina un ejecutor si falla su inicio, por lo que no puedes examinarlo. En su lugar, prueba la imagen en OwnSand. Crea un entorno aislado a partir de la plantilla con los mismos recursos que el perfil y ejecuta los comandos que necesites para tu trabajo:

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

El comando muestra la ruta de cada herramienta, la arquitectura y el estado HTTP de GitHub. Si falta una ruta, debes instalar la herramienta correspondiente.
