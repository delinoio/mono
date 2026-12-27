# OwnSand

OwnSand convierte los dispositivos de su equipo en una nube privada de sandboxes. Las personas y los programas crean, usan y eliminan sandboxes en esos dispositivos.

## A quién va dirigido

Use OwnSand cuando necesite máquinas aisladas de corta duración en su propio hardware, por ejemplo, para entornos de prueba, agentes de programación o trabajos que ejecutan código que no es de confianza. [SandRun](/es/guide/sandrun) usa OwnSand para ejecutar trabajos de GitHub Actions y sesiones de desarrollo.

OwnSand no proporciona equipos. Usted debe añadir al menos un dispositivo Linux, macOS o Windows antes de poder crear un sandbox.

## Cómo funciona OwnSand

- Una **organización** agrupa dispositivos, sandboxes, miembros y claves de API. No se comparte nada entre organizaciones.
- Un **dispositivo** es una máquina que ejecuta el agente de dispositivo de OwnSand. Pertenece a una sola organización.
- El **plano de control** es el servicio que aloja Delino. Selecciona un dispositivo para cada sandbox y comprueba los permisos de acceso. No ejecuta sandboxes.
- Una **imagen base** es el disco del que parte un nuevo sandbox. Usted la instala o la crea y permanece en el dispositivo.
- Un **sandbox** es una máquina virtual que se ejecuta en un dispositivo. Permanece en ese dispositivo hasta que finaliza.
- Una **instantánea** guarda el disco de un sandbox. Una **plantilla** asigna un nombre a una instantánea para que usted pueda crear sandboxes a partir de ella.

Puede usar OwnSand desde la [consola](https://console.delino.io/products/ownsand), la herramienta de línea de comandos `delino` o el SDK de Go. La consola no ejecuta comandos en un sandbox ni muestra archivos. Para ello, use la herramienta de línea de comandos o el SDK.

## Duración de un sandbox

Al crear un sandbox, usted define sus límites de tiempo. El **TTL de inactividad** pone fin a un sandbox que nadie usa. El **TTL máximo** le pone fin en un momento determinado, como máximo 7 días después de su creación. Cuando se alcanza cualquiera de estos límites, OwnSand elimina el sandbox y su disco. El TTL máximo es opcional. Sin él, un sandbox puede seguir en ejecución hasta que usted lo elimine o venza su TTL de inactividad.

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

- Delino solo proporciona una imagen base de Linux. Las imágenes base de macOS y Windows las crea usted.
- Un sandbox no acepta conexiones desde la red. Usted solo puede usarlo con comandos y archivos.
- Los comandos no reciben datos por la entrada estándar, por lo que los programas interactivos no funcionan.
- Detener o reiniciar el agente de dispositivo pone fin a todos los sandboxes del dispositivo, incluidos los que están en pausa.
- Un sandbox no se traslada a otro dispositivo.
- El SDK de TypeScript no está publicado.

## Configurar OwnSand

- [Inicio rápido](/es/guide/ownsand/quickstart): de una cuenta vacía a ejecutar un comando en un sandbox de un dispositivo Linux.
- [Dispositivos Linux](/es/guide/ownsand/linux-devices), [dispositivos macOS](/es/guide/ownsand/macos-devices) y [dispositivos Windows](/es/guide/ownsand/windows-devices): requisitos e instalación.
- [Imágenes base](/es/guide/ownsand/base-images): qué contiene cada imagen y cómo crearla o sustituirla.
- [Imágenes de Linux más grandes](/es/guide/ownsand/larger-linux-image): usar una distribución de Linux con un gestor de paquetes.
- [Administrar dispositivos](/es/guide/ownsand/manage-devices): límites, vaciado, actualizaciones y eliminación.

## Usar sandboxes

- [Sandboxes](/es/guide/ownsand/sandboxes): opciones de creación, estados, límites de tiempo, pausa y reanudación.
- [Comandos y archivos](/es/guide/ownsand/commands-and-files): ejecutar comandos y copiar archivos.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): guardar un sandbox ya preparado y crear otros a partir de él.
- [Redes](/es/guide/ownsand/networking): modos de red, conexiones y reglas del cortafuegos.

## Administración y referencia

- [Organizaciones y acceso](/es/guide/ownsand/organizations): miembros, roles y claves de API.
- [Herramienta de línea de comandos](/es/guide/ownsand/cli), [agente de dispositivo](/es/guide/ownsand/agent) y [SDK de Go](/es/guide/ownsand/go-sdk).
- [Seguridad y datos](/es/guide/ownsand/security): qué se almacena, dónde se almacena y cómo sustituir las credenciales.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): mensajes, causas y soluciones.

En [Cuentas y facturación](/es/guide/accounts-billing) se indican los precios de OwnSand.
