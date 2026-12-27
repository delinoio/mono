# OwnSand

OwnSand convierte los dispositivos de su equipo en una nube privada de sandboxes. Tanto las personas como los programas pueden crear, usar y eliminar sandboxes aislados en esos dispositivos.

## A quién va dirigido

Use OwnSand cuando necesite máquinas aisladas de corta duración en su propio hardware, por ejemplo, para entornos de prueba, agentes de programación o trabajos que ejecutan código no confiable. [SandRun](/es/guide/sandrun) usa OwnSand para ejecutar trabajos de GitHub Actions y sesiones de desarrollo.

OwnSand no proporciona equipos. Debe añadir al menos un dispositivo Linux, macOS o Windows antes de poder crear un sandbox.

## Cómo funciona OwnSand

- Una **organización** agrupa dispositivos, sandboxes, miembros y claves de API. No se comparte nada entre organizaciones.
- Un **dispositivo** es una máquina que ejecuta el agente de dispositivo de OwnSand. Pertenece a una sola organización.
- El **plano de control** es el servicio que aloja Delino. Selecciona un dispositivo para cada sandbox y comprueba los permisos de acceso. No ejecuta sandboxes.
- Una **imagen base** es el disco a partir del cual se inicia un sandbox nuevo. Usted la instala o la crea y la imagen permanece en el dispositivo.
- Un **sandbox** es una máquina virtual que se ejecuta en un único dispositivo. Permanece en ese dispositivo hasta que finaliza.
- Una **instantánea** guarda el disco de un sandbox. Una **plantilla** asigna un nombre a una instantánea para que pueda crear sandboxes a partir de ella.

Puede usar OwnSand desde la [consola](https://console.delino.io/products/ownsand), la herramienta de línea de comandos `delino` o el SDK de Go. La consola no ejecuta comandos en un sandbox ni muestra sus archivos. Para ello, use la herramienta de línea de comandos o el SDK.

## Tiempo de vida de un sandbox

Al crear un sandbox, establece sus límites de tiempo. El **TTL de inactividad** pone fin al sandbox cuando nadie lo usa. El **TTL máximo** pone fin al sandbox en un momento determinado, como máximo 7 días después de su creación. Cuando un sandbox alcanza cualquiera de los dos límites, OwnSand lo elimina junto con su disco. El TTL máximo es opcional. Si no lo establece, el sandbox puede seguir ejecutándose hasta que lo elimine o venza su TTL de inactividad.

## Dispositivos compatibles

| Dispositivo | Sandboxes      | Requisitos                                                                      |
| ----------- | -------------- | ------------------------------------------------------------------------------- |
| Linux       | Linux          | `amd64` o `arm64` con acceso a `/dev/kvm`                                       |
| macOS       | Linux, macOS   | Chip de Apple con macOS 15 o posterior                                          |
| Windows     | Linux, Windows | Windows Server o Windows 11 Pro, Enterprise o Education, con Hyper-V habilitado |

- Un sandbox tiene la misma arquitectura de procesador que su dispositivo. OwnSand no emula otras arquitecturas.
- Un Mac puede ejecutar como máximo dos sandboxes de macOS al mismo tiempo.
- Los sandboxes de Windows requieren un dispositivo x64. En esta versión no tienen acceso a la red.

## Limitaciones de esta versión

- Delino solo proporciona una imagen base de Linux. Debe crear usted mismo las imágenes base de macOS y Windows.
- Un sandbox no acepta conexiones desde la red. Solo puede usarlo mediante comandos y archivos.
- Los comandos no reciben datos por la entrada estándar, por lo que los programas interactivos no funcionan.
- Al detener o reiniciar el agente de dispositivo, finalizan los sandboxes en ejecución y, de forma predeterminada, los [sandboxes en pausa](/es/guide/ownsand/sandboxes#pause).
- Un sandbox no se traslada a otro dispositivo.
- El SDK de TypeScript no está publicado.

## Configurar OwnSand

- [Inicio rápido](/es/guide/ownsand/quickstart): desde una cuenta vacía hasta la ejecución de un comando en un sandbox en un dispositivo Linux.
- [Dispositivos Linux](/es/guide/ownsand/linux-devices), [dispositivos macOS](/es/guide/ownsand/macos-devices) y [dispositivos Windows](/es/guide/ownsand/windows-devices): requisitos e instalación.
- [Imágenes base](/es/guide/ownsand/base-images): qué contiene cada imagen y cómo crearla o reemplazarla.
- [Imágenes de Linux de mayor tamaño](/es/guide/ownsand/larger-linux-image): cómo usar una distribución de Linux con un gestor de paquetes.
- [Administrar dispositivos](/es/guide/ownsand/manage-devices): límites, vaciado, actualizaciones y eliminación.

## Usar sandboxes

- [Sandboxes](/es/guide/ownsand/sandboxes): opciones de creación, estados, límites de tiempo, pausa y reanudación.
- [Comandos y archivos](/es/guide/ownsand/commands-and-files): cómo ejecutar comandos y copiar archivos.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): cómo guardar un sandbox ya preparado y crear otros a partir de él.
- [Redes](/es/guide/ownsand/networking): modos de red, conexiones y reglas de cortafuegos.

## Administración y referencia

- [Organizaciones y acceso](/es/guide/ownsand/organizations): miembros, roles y claves de API.
- [Herramienta de línea de comandos](/es/guide/ownsand/cli), [agente de dispositivo](/es/guide/ownsand/agent) y [SDK de Go](/es/guide/ownsand/go-sdk).
- [Seguridad y datos](/es/guide/ownsand/security): qué se almacena, dónde se almacena y cómo reemplazar las credenciales.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): mensajes, causas y soluciones.

En [Cuentas y facturación](/es/guide/accounts-billing) encontrará los precios de OwnSand.
