# Imágenes de los ejecutores

Un ejecutor se inicia a partir de una imagen de OwnSand. La imagen debe contener las herramientas necesarias para el trabajo, ya que cada ejecutor se inicia como un sandbox nuevo y SandRun lo elimina al finalizar el trabajo.

Un perfil de ejecutor puede usar uno de estos dos orígenes:

- **Imagen base de OwnSand para el sistema operativo invitado:** la imagen que usted instaló en los dispositivos.
- **Plantilla de OwnSand:** el disco guardado de un sandbox en el que usted instaló las herramientas.

La imagen base de Linux que usted crea para OwnSand solo contiene BusyBox. Es suficiente para probar las sesiones de desarrollo, pero no para los trabajos de GitHub Actions ni las compilaciones habituales. Primero, [proporcione una imagen de Linux más completa](/es/guide/ownsand/larger-linux-image), por ejemplo, una de Debian o Ubuntu. Luego, añada sus herramientas mediante una plantilla.

## Requisitos para cada tipo de trabajo

Todos los ejecutores necesitan acceso a Internet. SandRun crea cada sandbox con acceso de red saliente.

| Trabajo                    | La imagen debe contener                                                                                                                                                 | SandRun instala si falta                            |
| -------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------- |
| Trabajos de GitHub Actions | `/bin/sh`, `curl` o `wget`, `tar` con gzip, `sha256sum` o `shasum`. En Linux: una distribución compatible con el ejecutor de GitHub Actions, con su gestor de paquetes. | Ejecutor de GitHub Actions en `/opt/actions-runner` |
| Sesiones de desarrollo     | `/bin/sh`, `tar`, `xargs` y las herramientas de su proyecto                                                                                                             | Nada                                                |

- Si la imagen ya contiene el ejecutor de GitHub Actions en `/opt/actions-runner`, SandRun lo usa.
- SandRun instala los programas que faltan cada vez que se inicia un ejecutor. Si la imagen ya los contiene, los ejecutores se inician más rápido y no dependen de la descarga.
- Para GitHub Actions, GitHub admite, entre otras, las siguientes distribuciones de Linux: Debian 10, Ubuntu 20.04, Fedora 29 y Red Hat Enterprise Linux 8, o versiones posteriores. Alpine Linux no figura en la lista.

## Propiedades de un ejecutor

- Los comandos, los trabajos y las sesiones se ejecutan como `root` en los sistemas invitados Linux y macOS. Algunas herramientas, como Homebrew, no permiten ejecutarse como `root`. Use otro usuario para ejecutarlas en sus scripts.
- Un sistema invitado Linux no tiene un gestor de servicios como `systemd`. Los servicios que usted instale no se inician solos, así que inícielos en el trabajo o la sesión.
- SandRun no instala ni inicia Docker. Los trabajos en contenedores, los contenedores de servicio y las acciones de Docker de GitHub Actions necesitan Docker, así que no los use a menos que los haya probado con su imagen.
- La arquitectura de la imagen debe coincidir con la del dispositivo. Una plantilla `amd64` no se ejecuta en un dispositivo `arm64`.

## Crear una plantilla

Necesita la [CLI de Delino](/es/guide/ownsand/cli) o la consola de OwnSand, además de una clave de API de OwnSand. Los comandos usan una imagen base de Debian o Ubuntu.

1. Cree un sandbox. Use el disco más pequeño que cubra sus necesidades, ya que un perfil de ejecutor no puede usar un disco más pequeño que el de la plantilla.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Instale las herramientas. En este ejemplo se añaden las herramientas para compilaciones de C o C++.

   ```sh
   delino ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Guarde una instantánea y copie su ID. Repita el segundo comando hasta que el estado sea `SNAPSHOT_STATE_READY`.

   ```sh
   delino ownsand snapshot create <sandbox-id>
   delino ownsand snapshot get <snapshot-id>
   ```

4. Si tiene más de un dispositivo para este trabajo, exporte la instantánea. Si no la exporta, solo el dispositivo que contiene la instantánea podrá iniciar ejecutores a partir de ella.

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

   OwnSand cobra por el almacenamiento de las instantáneas exportadas. Una instantánea exportada funciona en dispositivos con el mismo sistema operativo y la misma arquitectura.

5. Cree la plantilla y copie su ID de la salida del comando:

   ```sh
   delino ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

6. Elimine el sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

7. En la consola de SandRun, cree o edite un perfil de ejecutor. Seleccione **Plantilla de OwnSand** en **Origen** e introduzca el **ID de la plantilla**.

SandRun comprueba la plantilla al guardar el perfil. Rechaza las plantillas que no existen o que tienen un sistema operativo invitado distinto.

**Advertencia:** Todo el contenido de la plantilla está disponible para cada trabajo o sesión que la use. No guarde credenciales de larga duración en ella. Si una herramienta necesita una credencial, use una con el menor acceso posible.

## Plantillas de macOS

- Primero, cree la imagen base de macOS en el Mac. La [guía de OwnSand](/es/guide/ownsand) explica cómo hacerlo.
- Un Mac ejecuta como máximo dos sandboxes de macOS al mismo tiempo. Es un límite que impone Apple e incluye los sandboxes que no creó SandRun.
- OwnSand ejecuta como máximo un sandbox del mismo origen de macOS a la vez. Todos los sandboxes y las plantillas que usted haya creado a partir del mismo sandbox de macOS tienen el mismo origen. Por tanto, un perfil con una plantilla de macOS solo puede tener un ejecutor en marcha a la vez, aunque usted tenga más de un Mac.
- Elimine el sandbox de origen después de crear la plantilla. Mientras exista, no podrá iniciarse ningún ejecutor a partir de la plantilla.

Para tener dos ejecutores de macOS en marcha al mismo tiempo, use la imagen base como origen o cree una segunda plantilla a partir de otro sandbox y úsela en un segundo perfil.

## Actualizar una imagen

1. Cree un sandbox a partir de la plantilla actual con `delino ownsand sandbox create --template <template-id> --idle-ttl 2h --vcpu 2 --memory 4096 --disk 20`. `--memory` se indica en MiB y `--disk` en GiB.
2. Actualice las herramientas, guarde una nueva instantánea y cree una nueva plantilla.
3. Cambie el **ID de la plantilla** en el perfil de ejecutor.

Los ejecutores que ya se hayan iniciado conservarán la imagen anterior. Los nuevos ejecutores usarán la nueva. Cuando finalice el último ejecutor que use la imagen anterior, elimine la plantilla anterior y su instantánea en OwnSand.

## Probar una imagen

SandRun elimina los ejecutores que no consiguen iniciarse, por lo que usted no puede examinarlos. En su lugar, pruebe la imagen en OwnSand. Cree un sandbox a partir de la plantilla con los mismos recursos que el perfil y ejecute los comandos necesarios para su trabajo:

```sh
delino ownsand sandbox exec <sandbox-id> -- sh -c '
  if command -v sha256sum >/dev/null; then
    checksum=sha256sum
  elif command -v shasum >/dev/null; then
    checksum=shasum
  else
    printf "Install either sha256sum or shasum.\n" >&2
    exit 1
  fi
  command -v curl bash git tar "$checksum" && uname -m && curl -fsSI https://github.com | head -n 1
'
```

El comando muestra las rutas de las herramientas, la arquitectura y el estado HTTP de GitHub. Requiere `sha256sum` o `shasum`. Si ninguna de las dos herramientas está disponible, instale una en la imagen.
