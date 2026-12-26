# Imágenes de los ejecutores

Un ejecutor se inicia a partir de una imagen de OwnSand. La imagen debe contener las herramientas necesarias para el trabajo, ya que cada ejecutor se inicia como un entorno aislado nuevo y SandRun lo elimina al finalizar el trabajo.

Un perfil de ejecutor puede usar uno de estos dos orígenes:

- **Imagen base de OwnSand para el sistema operativo invitado:** la imagen que usted instaló en los dispositivos.
- **Plantilla de OwnSand:** el disco guardado de un entorno aislado en el que usted instaló las herramientas.

La imagen base de Linux que usted crea para OwnSand solo contiene BusyBox. Es suficiente para probar las sesiones de desarrollo, pero no para los trabajos de GitHub Actions, las sesiones de agentes ni las compilaciones habituales. Primero, [proporcione una imagen de Linux más completa](/es/guide/ownsand/larger-linux-image), por ejemplo, una de Debian o Ubuntu. Luego, añada sus herramientas mediante una plantilla.

## Requisitos para cada tipo de trabajo

Todos los ejecutores necesitan acceso a Internet. SandRun crea cada entorno aislado con acceso de red saliente.

| Trabajo                    | La imagen debe contener                                                                                                                                                 | SandRun instala si falta                            |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------- |
| Trabajos de GitHub Actions | `/bin/sh`, `curl` o `wget`, `tar` con gzip, `sha256sum` o `shasum`. En Linux: una distribución compatible con el ejecutor de GitHub Actions, con su gestor de paquetes. | Ejecutor de GitHub Actions en `/opt/actions-runner` |
| Claude Code                | `/bin/sh`, `git` 2.24 o posterior, `curl`, `bash`                                                                                                                       | Claude Code 2.1.224 o posterior                     |
| Cursor                     | `/bin/sh`, `curl`, `bash`                                                                                                                                               | CLI de Cursor (`agent`)                             |
| Devin                      | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                        | CLI de Devin (`devin`)                              |
| Sesiones de desarrollo     | `/bin/sh`, `tar`, `xargs` y las herramientas de su proyecto                                                                                                             | Nada                                                |

- Si la imagen ya contiene el ejecutor de GitHub Actions en `/opt/actions-runner`, SandRun lo usa. Lo mismo se aplica a `claude`, `agent` y `devin` si se encuentran en `PATH` o en `~/.local/bin`. SandRun solo vuelve a instalar `claude` si la versión es anterior a la 2.1.224.
- SandRun instala los programas que faltan cada vez que se inicia un ejecutor. Si la imagen ya los contiene, los ejecutores se inician más rápido y no dependen de la descarga.
- Un agente solo necesita `curl` y `bash` cuando SandRun debe instalar su programa. Los instaladores de los proveedores también usan comandos habituales como `tar`, `mktemp` y `sha256sum`.
- Cursor no necesita `git` para iniciarse, pero su agente necesita `git` para clonar un repositorio.
- Para GitHub Actions, GitHub admite, entre otras, las siguientes distribuciones de Linux: Debian 10, Ubuntu 20.04, Fedora 29 y Red Hat Enterprise Linux 8, o versiones posteriores. Alpine Linux no figura en la lista.

## Propiedades de un ejecutor

- Los comandos, los trabajos y las sesiones se ejecutan como `root` en los sistemas invitados Linux y macOS. Algunas herramientas, como Homebrew, no permiten ejecutarse como `root`. Use otro usuario para ejecutarlas en sus scripts.
- Un sistema invitado Linux no tiene un gestor de servicios como `systemd`. Los servicios que usted instale no se inician solos, así que inícielos en el trabajo o la sesión.
- SandRun no instala ni inicia Docker. Los trabajos en contenedores, los contenedores de servicio y las acciones de Docker de GitHub Actions necesitan Docker, así que no los use a menos que los haya probado con su imagen.
- La arquitectura de la imagen debe coincidir con la del dispositivo. Una plantilla `amd64` no se ejecuta en un dispositivo `arm64`.

## Crear una plantilla

Necesita la [CLI de OwnSand](/es/guide/ownsand) o la consola de OwnSand, además de una clave de API de OwnSand. Los comandos usan una imagen base de Debian o Ubuntu.

1. Cree un entorno aislado. Use el disco más pequeño que cubra sus necesidades, ya que un perfil de ejecutor no puede usar un disco más pequeño que el de la plantilla.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Instale las herramientas. En este ejemplo se añaden las herramientas para agentes y compilaciones de C o C++.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Opcional: Instale el programa de un agente para que los ejecutores se inicien más rápido. En este ejemplo se instala Claude Code.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
   ```

4. Guarde una instantánea y copie su ID. Repita el segundo comando hasta que el estado sea `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Si tiene más de un dispositivo para este trabajo, exporte la instantánea. Si no la exporta, solo el dispositivo que contiene la instantánea podrá iniciar ejecutores a partir de ella.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand cobra por el almacenamiento de las instantáneas exportadas. Una instantánea exportada funciona en dispositivos con el mismo sistema operativo y la misma arquitectura.

6. Cree la plantilla y copie su ID de la salida del comando:

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Elimine el entorno aislado:

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. En la consola de SandRun, cree o edite un perfil de ejecutor. Seleccione **Plantilla de OwnSand** en **Origen** e introduzca el **ID de la plantilla**.

Cuando el vínculo está activo, SandRun comprueba la plantilla al guardar el perfil. Rechaza las plantillas que no existen o que tienen un sistema operativo invitado distinto.

**Advertencia:** Todo el contenido de la plantilla está disponible para cada trabajo o sesión que la use. No guarde credenciales de larga duración en ella. Si una herramienta necesita una credencial, use una con el menor acceso posible.

## Plantillas de macOS

- Primero, cree la imagen base de macOS en el Mac. La [guía de OwnSand](/es/guide/ownsand) explica cómo hacerlo.
- Un Mac ejecuta como máximo dos entornos aislados de macOS al mismo tiempo. Es un límite que impone Apple e incluye los entornos aislados que no creó SandRun.
- OwnSand ejecuta como máximo un entorno aislado del mismo origen de macOS a la vez. Todos los entornos aislados y las plantillas que usted haya creado a partir del mismo entorno aislado de macOS tienen el mismo origen. Por tanto, un perfil con una plantilla de macOS solo puede tener un ejecutor en marcha a la vez, aunque usted tenga más de un Mac.
- Elimine el entorno aislado de origen después de crear la plantilla. Mientras exista, no podrá iniciarse ningún ejecutor a partir de la plantilla.

Para tener dos ejecutores de macOS en marcha al mismo tiempo, use la imagen base como origen o cree una segunda plantilla a partir de otro entorno aislado y úsela en un segundo perfil.

## Actualizar una imagen

1. Cree un entorno aislado a partir de la plantilla actual con `ownsand sandbox create --template <template-id>`.
2. Actualice las herramientas, guarde una nueva instantánea y cree una nueva plantilla.
3. Cambie el **ID de la plantilla** en el perfil de ejecutor.

Los ejecutores que ya se hayan iniciado conservarán la imagen anterior. Los nuevos ejecutores usarán la nueva. Cuando finalice el último ejecutor que use la imagen anterior, elimine la plantilla anterior y su instantánea en OwnSand.

## Probar una imagen

SandRun elimina los ejecutores que no consiguen iniciarse, por lo que usted no puede examinarlos. En su lugar, pruebe la imagen en OwnSand. Cree un entorno aislado a partir de la plantilla con los mismos recursos que el perfil y ejecute los comandos necesarios para su trabajo:

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

El comando muestra la ruta de cada herramienta, la arquitectura y el estado HTTP de GitHub. Si falta una ruta, debe instalar la herramienta correspondiente.
