# GitHub Actions

SandRun ejecuta trabajos de GitHub Actions en sus dispositivos. Cuando GitHub pone en cola un trabajo con una etiqueta de SandRun, SandRun inicia un nuevo sandbox, lo registra como ejecutor autohospedado para un solo trabajo y lo elimina cuando termina el trabajo.

## Antes de empezar

Necesita:

- Una organización de GitHub en github.com y una cuenta de GitHub con acceso de administrador a ella, por ejemplo, la de un propietario de la organización. SandRun solo conecta la organización para una cuenta de este tipo. No se admiten las cuentas personales ni GitHub Enterprise Server.
- Acceso de administrador a SandRun en su organización de Delino y dispositivos de OwnSand en esa organización. Consulte [Usar dispositivos de OwnSand](/es/guide/sandrun/ownsand-link).
- Una imagen que cumpla los [requisitos para los trabajos de GitHub Actions](/es/guide/sandrun/images). La imagen base de BusyBox no los cumple.
- Una cuenta de facturación con una suscripción activa y crédito, a la que esté vinculada su organización de Delino. Cada trabajo que comienza en un ejecutor de SandRun cuesta 5 créditos. Consulte [Configurar la facturación](/es/guide/accounts-billing#set-up-billing).

## Conectar una organización de GitHub

1. En la [consola de SandRun](https://console.delino.io/products/sandrun), abra **Integraciones** y seleccione **Conectar GitHub**.
2. En GitHub, seleccione la organización. Seleccione todos los repositorios o solo aquellos cuyos trabajos quiera ejecutar con SandRun. Instale la aplicación y apruebe la solicitud.
3. GitHub le devuelve a la consola de SandRun y la consola vincula la instalación. Si la consola le pide que elija una organización, seleccione la organización de SandRun en la que usted inició el proceso y seleccione **Vincular instalación**.

La sección **GitHub** de **Integraciones** muestra la organización con el estado **Activa** y su grupo de ejecutores.

El enlace que abre **Conectar GitHub** es de un solo uso y caduca a los 10 minutos. Si ha caducado, vuelva a empezar desde **Integraciones**. Una organización de GitHub solo puede vincularse a una organización de SandRun. Una organización de SandRun puede conectar varias organizaciones de GitHub.

La aplicación tiene estos permisos:

| Permiso                                            | Uso                                                                                                               |
| -------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------- |
| Organización, ejecutores autohospedados: escritura | Crear y eliminar ejecutores, enumerar los grupos de ejecutores y comprobar su acceso de administrador al conectar |
| Repositorio, acciones: lectura                     | Recibir un evento cuando un trabajo se pone en cola, empieza o termina                                            |
| Repositorio, metadatos: lectura                    | GitHub lo exige para todas las aplicaciones                                                                       |

La aplicación no puede leer su código. Cada trabajo obtiene acceso al repositorio mediante su propio `GITHUB_TOKEN`, como en cualquier ejecutor.

## Seleccionar los repositorios

Un trabajo solo se ejecuta en SandRun cuando se cumplen estas dos condiciones:

- La aplicación de GitHub está instalada en el repositorio. De lo contrario, SandRun no detecta el trabajo. Usted puede cambiar los repositorios en la configuración de la aplicación en GitHub.
- El grupo de ejecutores permite el acceso al repositorio. SandRun registra sus ejecutores en el grupo **Default**, a menos que usted seleccione otro.

Para usar otro grupo de ejecutores, créelo primero en GitHub. GitHub solo permite grupos adicionales en sus planes Team y Enterprise. A continuación, abra **Integraciones**, seleccione **Cambiar grupo de ejecutores** y elija el grupo. Los ejecutores que se inicien después del cambio usarán el nuevo grupo.

## Crear un perfil de ejecutor

1. Abra **Perfiles de ejecutor** y seleccione **Crear perfil de ejecutor**.
2. En **Tipo de carga de trabajo**, seleccione **Trabajo de GitHub** y complete los demás campos. Encontrará una explicación de cada uno en [Perfiles de ejecutor](/es/guide/sandrun/profiles).
3. Guarde el perfil. La lista muestra la etiqueta para `runs-on` con un botón para copiarla.

La etiqueta se compone del prefijo `sandrun-` y el nombre del perfil. Configure un **TTL máximo** superior a la duración de su trabajo más largo, porque un sandbox que alcanza ese límite se detiene en mitad del trabajo.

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

- Use exactamente una etiqueta de SandRun. Puede añadir `self-hosted`, por ejemplo, `runs-on: [self-hosted, sandrun-linux-build]`.
- No añada otras etiquetas, como `linux` o `x64`. SandRun ignora los trabajos que las incluyen y estos permanecen en la cola de GitHub.
- La etiqueta debe corresponder al nombre de un perfil existente. SandRun ignora cualquier otro nombre.

Para ejecutar un trabajo en dos sistemas, ponga ambas etiquetas en una matriz:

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

## Qué verá cuando se ejecute un trabajo

1. GitHub muestra el trabajo en cola. Las páginas **Vista general** y **Solicitudes** de SandRun muestran una solicitud con el estado **En cola**, el repositorio y el nombre del trabajo.
2. SandRun crea un sandbox e inicia el programa del ejecutor. La página **Ejecutores** muestra los estados **Creando**, **Preparando** y **A la espera de tareas**. El primer inicio de una imagen que no incluye el programa del ejecutor tarda más porque SandRun lo instala.
3. GitHub asigna el trabajo a un ejecutor. La solicitud pasa al estado **En ejecución** y el ejecutor al estado **Ocupado**. El nombre del ejecutor en GitHub se compone del prefijo `sandrun-` y su ID de ejecutor.
4. El trabajo termina. La solicitud pasa al estado **Finalizada** con el motivo **Completada**, tanto si el trabajo se completó correctamente como si falló. Los registros y el resultado del trabajo están disponibles en GitHub.

Es GitHub, no SandRun, quien selecciona el ejecutor de cada trabajo. Cuando hay dos trabajos en espera con la misma etiqueta, el ejecutor que SandRun inició para uno de ellos puede hacerse cargo del otro. SandRun inicia un ejecutor por cada trabajo en espera, de modo que todos los trabajos tienen un ejecutor.

## Cancelación, límites de tiempo y nuevas ejecuciones

| Evento                                                                  | Resultado                                                                                                                                                                                                                                 |
| ----------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Usted cancela el flujo de trabajo mientras el trabajo está en espera    | La solicitud finaliza con el estado **Cancelada**. SandRun elimina el ejecutor que ya no se necesita.                                                                                                                                     |
| Usted cancela el flujo de trabajo mientras el trabajo está en ejecución | GitHub detiene el trabajo en el ejecutor. SandRun elimina el sandbox.                                                                                                                                                                     |
| El trabajo alcanza el límite de `timeout-minutes`                       | GitHub cancela el trabajo. El valor predeterminado de GitHub es de 360 minutos.                                                                                                                                                           |
| La solicitud supera el **Tiempo máximo de espera en cola**              | La solicitud finaliza con el estado **Caducada**. SandRun no inicia ningún ejecutor para ella, pero el trabajo permanece en la cola de GitHub hasta que un ejecutor se hace cargo de él o GitHub lo da por terminado al cabo de 24 horas. |
| Un administrador selecciona **Cancelar** en una solicitud en espera     | Ocurre lo mismo que en el caso anterior: el trabajo permanece en la cola de GitHub. Cancele también el flujo de trabajo en GitHub.                                                                                                        |
| El sandbox alcanza el **TTL máximo** o se pierde un dispositivo         | El ejecutor desaparece. GitHub marca el trabajo como fallido tras perder la conexión.                                                                                                                                                     |
| Usted vuelve a ejecutar el trabajo                                      | GitHub crea un nuevo trabajo, por lo que SandRun crea una nueva solicitud y un nuevo sandbox.                                                                                                                                             |

## Datos entre trabajos

Cada trabajo se inicia en un nuevo sandbox. Los archivos, los contenedores y las cachés de herramientas del trabajo anterior no están disponibles. Para conservar datos entre trabajos, use estos métodos:

- `actions/cache` y `actions/upload-artifact` guardan los datos en GitHub.
- Una [plantilla](/es/guide/sandrun/images) contiene las herramientas y dependencias que necesitan todos los trabajos.

## Funciones que requieren configuración adicional

- **Trabajos en contenedores, contenedores de servicios y acciones de Docker:** GitHub solo los admite en Linux con Docker. SandRun no instala ni inicia Docker. No los use a menos que los haya probado con su imagen.
- **Acciones de configuración**, como `actions/setup-node`: descargan la herramienta en cada trabajo. Para ahorrar ese tiempo, instale la herramienta en la imagen.
- **Homebrew en macOS:** los trabajos se ejecutan como `root` y Homebrew no permite su ejecución como `root`. Instale los paquetes en la imagen.
- **Trabajos de Windows:** no disponibles.

## Repositorios públicos y bifurcaciones

**Advertencia:** Una pull request procedente de una bifurcación puede ejecutar su propio código en un ejecutor autohospedado. Cada trabajo dispone de una máquina virtual nueva y no puede conectarse a la red local, pero puede usar los recursos del dispositivo e Internet. GitHub recomienda usar ejecutores autohospedados solo en repositorios privados.

- Cada grupo de ejecutores de GitHub tiene una opción que permite el uso de repositorios públicos. Manténgala desactivada a menos que acepte el riesgo.
- En la configuración de Actions de la organización de GitHub, exija aprobación para los flujos de trabajo de colaboradores externos.
- No incluya secretos en la imagen. Todo el código del trabajo puede leerlos.

## Suspender, desinstalar o desconectar

- Cuando usted suspende la aplicación en GitHub, la instalación pasa al estado **Suspendida**. SandRun cancela las solicitudes en espera de esa instalación e ignora los nuevos trabajos hasta que usted vuelva a activar la aplicación.
- Cuando usted desinstala la aplicación en GitHub, la instalación pasa al estado **Eliminada**. Seleccione **Desvincular** para quitarla de la lista.
- Cuando usted selecciona **Desvincular** en **Integraciones**, SandRun cancela las solicitudes en espera y elimina los ejecutores en espera. Los trabajos de los ejecutores ocupados aún pueden terminar en GitHub, pero SandRun deja de mostrarlos. La aplicación sigue instalada en GitHub.

Para volver a conectar la misma organización de GitHub, desinstale la aplicación en GitHub y, a continuación, seleccione **Conectar GitHub**.

Si cambia el nombre de la organización de GitHub y no se inician nuevos ejecutores, desvincule la instalación y vuelva a conectarla.

## Pasos siguientes

- [Imágenes de ejecutor](/es/guide/sandrun/images)
- [Cola y ejecutores](/es/guide/sandrun/queue)
- [Solución de problemas](/es/guide/sandrun/troubleshooting)
