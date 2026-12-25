# GitHub Actions

SandRun ejecuta los trabajos de los flujos de trabajo de GitHub Actions en tus dispositivos. Cuando GitHub pone en cola un trabajo con una etiqueta de SandRun, SandRun inicia un nuevo entorno aislado, lo registra como ejecutor autohospedado para un solo trabajo y lo elimina cuando termina el trabajo.

## Antes de empezar

Necesitas:

- Una organización de GitHub en github.com y una cuenta con permisos para instalar aplicaciones de GitHub en ella. No se admiten las cuentas personales ni GitHub Enterprise Server.
- El rol de propietario o administrador en la organización de SandRun y un [vínculo con OwnSand](/es/guide/sandrun/ownsand-link) activo.
- Una imagen que cumpla los [requisitos para los trabajos de GitHub Actions](/es/guide/sandrun/images). La imagen base de BusyBox no los cumple.

## Conectar una organización de GitHub

1. En la [consola de SandRun](https://sandrun.delino.io), abre **Integraciones** y selecciona **Conectar GitHub**.
2. En GitHub, selecciona la organización. Selecciona todos los repositorios o solo aquellos cuyos trabajos deba ejecutar SandRun. Instala la aplicación y aprueba la solicitud.
3. GitHub te devuelve a la consola de SandRun y la consola vincula la instalación. Si la consola te pide que elijas una organización, selecciona la organización de SandRun en la que iniciaste el proceso y selecciona **Vincular instalación**.

La sección **GitHub** de **Integraciones** muestra la organización con el estado **Activa** y su grupo de ejecutores.

El enlace que abre **Conectar GitHub** es de un solo uso y tiene una validez de 10 minutos. Si ya no es válido, vuelve a empezar desde **Integraciones**. Una organización de GitHub solo puede vincularse a una organización de SandRun. Una organización de SandRun puede conectar varias organizaciones de GitHub.

La aplicación tiene estos permisos:

| Permiso                                            | Uso                                                                    |
| -------------------------------------------------- | ---------------------------------------------------------------------- |
| Organización, ejecutores autohospedados: escritura | Crear y eliminar ejecutores y enumerar los grupos de ejecutores        |
| Repositorio, acciones: lectura                     | Recibir un evento cuando un trabajo se pone en cola, empieza o termina |
| Repositorio, metadatos: lectura                    | GitHub lo exige para todas las aplicaciones                            |

La aplicación no puede leer tu código. Cada trabajo obtiene acceso al repositorio mediante su propio `GITHUB_TOKEN`, como en cualquier ejecutor.

## Seleccionar los repositorios

Un trabajo solo se ejecuta en SandRun cuando se cumplen estas dos condiciones:

- La aplicación de GitHub está instalada en el repositorio. De lo contrario, SandRun no detecta el trabajo. Puedes cambiar los repositorios en la configuración de la aplicación en GitHub.
- El grupo de ejecutores permite el acceso al repositorio. SandRun registra sus ejecutores en el grupo **Default**, a menos que selecciones otro.

Para usar otro grupo de ejecutores, créalo primero en GitHub. GitHub solo permite grupos adicionales en sus planes Team y Enterprise. A continuación, abre **Integraciones**, selecciona **Cambiar grupo de ejecutores** y elige el grupo. Los ejecutores que se inicien después del cambio usarán el nuevo grupo.

## Crear un perfil de ejecutor

1. Abre **Perfiles de ejecutor** y selecciona **Crear perfil de ejecutor**.
2. En **Tipo de carga de trabajo**, selecciona **Trabajo de GitHub** y completa los demás campos. Encontrarás una explicación de cada uno en [Perfiles de ejecutor](/es/guide/sandrun/profiles).
3. Guarda el perfil. La lista muestra la etiqueta para `runs-on` con un botón para copiarla.

La etiqueta se compone del prefijo `sandrun-` y el nombre del perfil. Establece un **TTL máximo** superior a la duración del trabajo más largo. Si un entorno aislado alcanza ese límite, se detiene en mitad del trabajo.

## Usar la etiqueta en un flujo de trabajo

Para un perfil llamado `linux-build`:

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Reglas para `runs-on`:

- Usa exactamente una etiqueta de SandRun. Puedes añadir `self-hosted`, por ejemplo, `runs-on: [self-hosted, sandrun-linux-build]`.
- No añadas otras etiquetas, como `linux` o `x64`. SandRun ignora los trabajos que las incluyen y estos permanecen en la cola de GitHub.
- La etiqueta debe corresponder al nombre de un perfil existente. SandRun ignora cualquier otro nombre.

Para ejecutar un trabajo en dos sistemas, usa las etiquetas en una matriz:

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## Qué verás cuando se ejecute un trabajo

1. GitHub muestra el trabajo en cola. Las páginas **Resumen** y **Solicitudes** de SandRun muestran una solicitud con el estado **En cola**, el repositorio y el nombre del trabajo.
2. SandRun crea un entorno aislado e inicia el programa del ejecutor. La página **Ejecutores** muestra los estados **Creando**, **Preparando** y **En espera de trabajo**. El primer inicio de una imagen que no incluye el programa del ejecutor tarda más porque SandRun lo instala.
3. GitHub asigna el trabajo a un ejecutor. La solicitud pasa al estado **En ejecución** y el ejecutor al estado **Ocupado**. El nombre del ejecutor en GitHub se compone del prefijo `sandrun-` y su ID de ejecutor.
4. El trabajo termina. La solicitud pasa al estado **Finalizada** con el motivo **Completado**, tanto si el trabajo se completó correctamente como si falló. Los registros y el resultado del trabajo están disponibles en GitHub.

Es GitHub, no SandRun, quien selecciona el ejecutor de cada trabajo. Cuando hay dos trabajos en espera con la misma etiqueta, el ejecutor que SandRun inició para uno de ellos puede hacerse cargo del otro. SandRun inicia un ejecutor por cada trabajo en espera, de modo que todos los trabajos tienen un ejecutor.

## Cancelación, límites de tiempo y nuevas ejecuciones

| Evento                                                                  | Resultado                                                                                                                                                                                                                                 |
| ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Cancelas el flujo de trabajo mientras el trabajo está en espera         | La solicitud finaliza con el motivo **Cancelada**. SandRun elimina el ejecutor que ya no se necesita.                                                                                                                                     |
| Cancelas el flujo de trabajo mientras el trabajo está en ejecución      | GitHub detiene el trabajo en el ejecutor. SandRun elimina el entorno aislado.                                                                                                                                                             |
| El trabajo alcanza el límite de `timeout-minutes`                       | GitHub cancela el trabajo. El valor predeterminado de GitHub es de 360 minutos.                                                                                                                                                           |
| La solicitud supera el **Tiempo máximo de espera en cola**              | La solicitud finaliza con el motivo **Caducada**. SandRun no inicia ningún ejecutor para ella, pero el trabajo permanece en la cola de GitHub hasta que un ejecutor se hace cargo de él o GitHub lo da por terminado al cabo de 24 horas. |
| Un administrador selecciona **Cancelar** en una solicitud en espera     | Ocurre lo mismo que en el caso anterior: el trabajo permanece en la cola de GitHub. Cancela también el flujo de trabajo en GitHub.                                                                                                        |
| El entorno aislado alcanza el **TTL máximo** o se pierde un dispositivo | El ejecutor desaparece. GitHub marca el trabajo como fallido tras perder la conexión.                                                                                                                                                     |
| Vuelves a ejecutar el trabajo                                           | GitHub crea un nuevo trabajo, por lo que SandRun crea una nueva solicitud y un nuevo entorno aislado.                                                                                                                                     |

## Datos entre trabajos

Cada trabajo se inicia en un nuevo entorno aislado. Los archivos, los contenedores y las cachés de herramientas del trabajo anterior no están disponibles. Usa estos métodos:

- `actions/cache` y `actions/upload-artifact` guardan los datos en GitHub.
- Una [plantilla](/es/guide/sandrun/images) contiene las herramientas y dependencias que necesitan todos los trabajos.

## Funciones que requieren configuración adicional

- **Trabajos en contenedores, contenedores de servicios y acciones de Docker:** GitHub solo los admite en Linux con Docker. SandRun no instala ni inicia Docker. No los uses a menos que los hayas probado con tu imagen.
- **Acciones de configuración**, como `actions/setup-node`: descargan la herramienta en cada trabajo. Instala la herramienta en la imagen para ahorrar ese tiempo.
- **Homebrew en macOS:** los trabajos se ejecutan como `root` y Homebrew no permite su ejecución como `root`. Instala los paquetes en la imagen.
- **Trabajos de Windows:** no disponibles.

## Repositorios públicos y bifurcaciones

**Advertencia:** Una solicitud de incorporación de cambios procedente de una bifurcación puede ejecutar su propio código en un ejecutor autohospedado. Cada trabajo dispone de una máquina virtual nueva y no puede conectarse a tu red local, pero puede usar los recursos de tu dispositivo e Internet. GitHub recomienda usar ejecutores autohospedados solo en repositorios privados.

- Cada grupo de ejecutores de GitHub tiene una opción que permite el uso de repositorios públicos. Mantenla desactivada a menos que aceptes el riesgo.
- En la configuración de Actions de la organización de GitHub, exige aprobación para los flujos de trabajo de colaboradores externos.
- No incluyas secretos en la imagen. Todo el código del trabajo puede leerlos.

## Suspender, desinstalar o desconectar

- Cuando suspendes la aplicación en GitHub, la instalación pasa al estado **Suspendida**. SandRun cancela las solicitudes en espera de esa instalación e ignora los nuevos trabajos hasta que vuelvas a activar la aplicación.
- Cuando desinstalas la aplicación en GitHub, la instalación pasa al estado **Eliminada**. Selecciona **Desvincular** para quitarla de la lista.
- Cuando seleccionas **Desvincular** en **Integraciones**, SandRun cancela las solicitudes en espera y elimina los ejecutores en espera. Los trabajos de los ejecutores ocupados aún pueden terminar en GitHub, pero SandRun deja de mostrarlos. La aplicación sigue instalada en GitHub.

Para volver a conectar la misma organización de GitHub, desinstala la aplicación en GitHub y, a continuación, selecciona **Conectar GitHub**.

Si cambias el nombre de la organización de GitHub y no se inician nuevos ejecutores, desvincula la instalación y vuelve a conectarla.

## Pasos siguientes

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Cola y ejecutores](/es/guide/sandrun/queue)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
