# OwnSand

OwnSand convierte los dispositivos de tu equipo en una nube privada de entornos aislados. Las personas y los programas crean, usan y eliminan entornos aislados en esos dispositivos.

## A quién va dirigido

Usa OwnSand cuando necesites máquinas aisladas de corta duración y quieras ejecutarlas en tu propio hardware. Algunos ejemplos son los entornos de prueba, los agentes de programación y las tareas que ejecutan código que no es de confianza. [SandRun](/es/guide/sandrun) usa OwnSand para ejecutar tareas de GitHub Actions y sesiones de agentes.

OwnSand no proporciona equipos. Debes añadir al menos un dispositivo Linux, macOS o Windows antes de poder crear un entorno aislado.

## Cómo funciona OwnSand

- Una **organización** agrupa dispositivos, entornos aislados, miembros y claves de API. No se comparte nada entre organizaciones.
- Un **dispositivo** es una máquina que ejecuta el agente de dispositivo de OwnSand. Pertenece a una sola organización.
- El **plano de control** es el servicio que aloja Delino. Selecciona un dispositivo para cada entorno aislado y comprueba los permisos de acceso. No ejecuta entornos aislados.
- Una **imagen base** es el disco del que parte un nuevo entorno aislado. Tú la creas y permanece en el dispositivo.
- Un **entorno aislado** es una máquina virtual que se ejecuta en un dispositivo. Permanece en ese dispositivo hasta que finaliza.
- Una **instantánea** guarda el disco de un entorno aislado. Una **plantilla** asigna un nombre a una instantánea para que puedas crear entornos aislados a partir de ella.

Puedes usar OwnSand desde la [consola](https://ownsand.delino.io), la herramienta de línea de comandos `ownsand` o el SDK de Go. La consola no ejecuta comandos en un entorno aislado ni muestra archivos. Para ello, usa la herramienta de línea de comandos o el SDK.

## Duración de un entorno aislado

Al crear un entorno aislado, defines sus límites de tiempo. El **TTL de inactividad** pone fin a un entorno aislado que nadie usa. El **TTL máximo** pone fin al entorno en un momento determinado, como máximo 7 días después de su creación. OwnSand elimina el entorno aislado y su disco cuando se alcanza cualquiera de estos límites. El TTL máximo es opcional. Un entorno aislado sin este límite puede seguir ejecutándose hasta que lo elimines o venza su TTL de inactividad.

## Dispositivos compatibles

| Dispositivo | Entornos aislados | Requisitos                                                                      |
| ----------- | ----------------- | ------------------------------------------------------------------------------- |
| Linux       | Linux             | `amd64` o `arm64` con acceso a `/dev/kvm`                                       |
| macOS       | Linux, macOS      | Chip de Apple con macOS 15 o posterior                                          |
| Windows     | Linux, Windows    | Windows Server o Windows 11 Pro, Enterprise o Education, con Hyper-V habilitado |

- Un entorno aislado tiene la misma arquitectura de procesador que su dispositivo. OwnSand no emula otras arquitecturas.
- Un Mac puede ejecutar como máximo dos entornos aislados de macOS al mismo tiempo.
- Los entornos aislados de Windows requieren un dispositivo x64. En esta versión no tienen acceso a la red.

## Limitaciones de esta versión

- Delino no proporciona imágenes base. Tú las creas.
- Un entorno aislado no acepta conexiones desde la red. Solo puedes usarlo mediante comandos y archivos.
- Los comandos no reciben datos por la entrada estándar, por lo que los programas interactivos no funcionan.
- Detener o reiniciar el agente de dispositivo pone fin a todos los entornos aislados del dispositivo, incluidos los que están en pausa.
- Un entorno aislado no se traslada a otro dispositivo.
- El SDK de TypeScript no está publicado.

## Configurar OwnSand

- [Inicio rápido](/es/guide/ownsand/quickstart): desde una cuenta vacía hasta la ejecución de un comando en un entorno aislado con un dispositivo Linux.
- [Dispositivos Linux](/es/guide/ownsand/linux-devices), [dispositivos macOS](/es/guide/ownsand/macos-devices) y [dispositivos Windows](/es/guide/ownsand/windows-devices): requisitos e instalación.
- [Imágenes base](/es/guide/ownsand/base-images): qué contiene cada imagen y cómo crearla o sustituirla.
- [Imágenes de Linux más grandes](/es/guide/ownsand/larger-linux-image): usar una distribución de Linux con un gestor de paquetes.
- [Gestionar dispositivos](/es/guide/ownsand/manage-devices): límites, vaciado, actualizaciones y eliminación.

## Usar entornos aislados

- [Entornos aislados](/es/guide/ownsand/sandboxes): opciones de creación, estados, límites de tiempo, pausa y reanudación.
- [Comandos y archivos](/es/guide/ownsand/commands-and-files): ejecutar comandos y copiar archivos.
- [Instantáneas y plantillas](/es/guide/ownsand/snapshots-and-templates): guardar un entorno aislado ya preparado y crear otros a partir de él.
- [Redes](/es/guide/ownsand/networking): modos de red, conexiones y reglas del cortafuegos.

## Administración y referencia

- [Organizaciones y acceso](/es/guide/ownsand/organizations): miembros, roles y claves de API.
- [Herramienta de línea de comandos](/es/guide/ownsand/cli), [agente de dispositivo](/es/guide/ownsand/agent) y [SDK de Go](/es/guide/ownsand/go-sdk).
- [Seguridad y datos](/es/guide/ownsand/security): qué se almacena, dónde se almacena y cómo sustituir las credenciales.
- [Solución de problemas](/es/guide/ownsand/troubleshooting): mensajes, causas y soluciones.

En [Cuentas y facturación](/es/guide/accounts-billing) se indican los precios de OwnSand.
