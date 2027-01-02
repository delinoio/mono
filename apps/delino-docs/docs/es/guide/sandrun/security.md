# Seguridad y datos

SandRun controla el trabajo y sus dispositivos lo ejecutan. En esta página se explica adónde van los datos, quién puede leerlos y cómo reemplazar las credenciales.

## Dónde se ejecuta el trabajo

- Cada trabajo o sesión se ejecuta en su propia máquina virtual en un dispositivo de su organización de OwnSand. SandRun no ejecuta código de los clientes en sus servidores.
- SandRun utiliza cada sandbox para un solo trabajo o sesión y luego lo elimina junto con su disco.
- Un ejecutor puede conectarse a Internet. No puede conectarse al dispositivo ni a su red local.
- Los comandos y los trabajos se ejecutan como `root` en la máquina virtual, no en el dispositivo.

## Qué almacena SandRun

| Datos                                                                                                       | Almacenamiento en SandRun                              |
| ----------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| Configuración y perfiles de ejecutor                                                                        | Hasta que los elimine o elimine la organización        |
| Clave de API personal                                                                                       | Solo un hash y los primeros caracteres para mostrarlos |
| Solicitudes y ejecutores: fechas y horas, estados, dispositivo, nombre del repositorio y nombre del trabajo | Al menos 30 días después de que finalicen              |
| Etiquetas de las sesiones de desarrollo                                                                     | Junto con la solicitud                                 |
| Eventos de auditoría                                                                                        | 90 días                                                |
| Comandos, variables de entorno, salida y archivos                                                           | No se almacenan                                        |

Los comandos, la salida y los archivos de las sesiones de desarrollo pasan por el servicio de SandRun en su trayecto de ida y vuelta al dispositivo. Las conexiones están cifradas, pero SandRun procesa los datos en memoria para reenviarlos. SandRun no los almacena ni los registra. No incluya secretos en los nombres ni en las etiquetas.

## Datos en otros servicios

- **GitHub Actions:** El ejecutor envía los registros, las cachés y los artefactos de cada trabajo directamente a GitHub.
- **OwnSand:** Las instantáneas exportadas se conservan en el almacenamiento de Delino. Todos los demás datos de los sandboxes permanecen en los dispositivos.

## Credenciales

| Credencial                        | Quién puede leerla                                                               |
| --------------------------------- | -------------------------------------------------------------------------------- |
| Registro de un ejecutor en GitHub | El código del trabajo. El registro solo es válido para un ejecutor y un trabajo. |
| Clave de API personal             | La persona que la creó, solo en el momento de crearla                            |

Las sesiones de desarrollo no reciben ninguna credencial de SandRun. Solo contienen lo que usted copia o les pasa.

SandRun utiliza los dispositivos de OwnSand de la misma organización, por lo que no necesita compartir una clave de API de OwnSand con SandRun.

## Quién puede ver qué

- Los miembros de SandRun pueden ver las solicitudes, los nombres de los repositorios y los trabajos, las etiquetas de las sesiones de desarrollo y los eventos de auditoría. Las sesiones que otro producto inicia en su nombre no aparecen en la lista de sesiones ni en la cola de SandRun.
- Solo el propietario de una sesión de desarrollo puede ejecutar comandos y leer archivos en ella. Esta regla también se aplica a los administradores.
- Ni los miembros ni las claves de API de la organización pueden ejecutar comandos en los sandboxes de los ejecutores a través de OwnSand. Quien tenga acceso de administrador a un dispositivo puede leer el contenido de los sandboxes de ese dispositivo. Conceda este acceso solo a personas a quienes confiaría todo el trabajo.

## Recomendaciones

1. No guarde credenciales en las plantillas. Todos los trabajos que utilicen la plantilla podrán leerlas.
2. Establezca plazos de caducidad cortos para las claves de API personales y utilice una clave para cada programa.
3. No ejecute trabajos de repositorios públicos a menos que acepte que una bifurcación pueda ejecutar código en sus dispositivos. Consulte [GitHub Actions](/es/guide/sandrun/github-actions).
4. Revise los [eventos de auditoría](/es/guide/sandrun/organization) con regularidad.

## Reemplazar una credencial

| Credencial            | Pasos                                                                                                                                                    |
| --------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Clave de API personal | Cree una clave nueva, configure sus programas para que la utilicen y luego revoque la anterior. Consulte [Organización](/es/guide/sandrun/organization). |
| GitHub App            | No tiene que hacer nada. SandRun crea un registro nuevo para cada ejecutor.                                                                              |

Si se ha filtrado una clave de API personal, revóquela primero. Los programas que la utilizan dejarán de funcionar hasta que les proporcione una clave nueva.

## Acceso a la red

| Desde                      | Hacia                                                                                                  |
| -------------------------- | ------------------------------------------------------------------------------------------------------ |
| Su equipo (CLI, MCP, SDK)  | `https://sandrun.api.delino.io`                                                                        |
| Navegador                  | `https://console.delino.io`, `https://sandrun.api.delino.io` y la página de inicio de sesión de Delino |
| Ejecutor de GitHub Actions | GitHub y los servidores que utilizan sus trabajos                                                      |

SandRun nunca se conecta directamente a su red. Utiliza la conexión que abre el agente de OwnSand en el dispositivo.

## Informar de un problema de seguridad

No informe de un problema de seguridad en público. [Envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
