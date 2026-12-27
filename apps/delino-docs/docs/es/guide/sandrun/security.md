# Seguridad y datos

SandRun controla el trabajo y sus dispositivos lo ejecutan. En esta página se explica adónde van los datos, quién puede leerlos y cómo sustituir las credenciales.

## Dónde se ejecuta el trabajo

- Cada trabajo o sesión se ejecuta en su propia máquina virtual en un dispositivo de su organización de OwnSand. SandRun no ejecuta código de los clientes en sus servidores.
- SandRun utiliza cada sandbox para un solo trabajo o sesión y luego lo elimina junto con su disco.
- Un ejecutor puede conectarse a Internet. No puede conectarse al dispositivo ni a su red local.
- Los comandos y los trabajos se ejecutan como `root` en la máquina virtual, no en el dispositivo.

## Qué almacena SandRun

| Datos                                                                                                | Almacenamiento en SandRun                              |
| ---------------------------------------------------------------------------------------------------- | ------------------------------------------------------ |
| Configuración y perfiles de runner                                                                   | Hasta que usted elimine los datos o la organización    |
| Clave de API personal                                                                                | Solo un hash y los primeros caracteres para mostrarlos |
| Solicitudes y ejecutores: tiempos, estados, dispositivo, nombre del repositorio y nombre del trabajo | Al menos 30 días después de que finalicen              |
| Etiquetas de las sesiones de desarrollo                                                              | Junto con la solicitud                                 |
| Eventos de auditoría                                                                                 | 90 días                                                |
| Comandos, variables de entorno, salida y archivos                                                    | No se almacenan                                        |

Los comandos, la salida y los archivos de las sesiones de desarrollo pasan por el servicio de SandRun en el trayecto de ida y vuelta al dispositivo. Las conexiones están cifradas, pero SandRun procesa los datos en memoria para reenviarlos. SandRun no los almacena ni los registra. No incluya secretos en los nombres ni en las etiquetas.

## Datos en otros servicios

- **GitHub Actions:** El ejecutor envía los registros, las cachés y los artefactos de un trabajo directamente a GitHub.
- **OwnSand:** Las instantáneas exportadas se guardan en el almacenamiento de Delino. Todos los demás datos de los sandboxes permanecen en los dispositivos.

## Credenciales

| Credencial                        | Quién puede leerla                                                                    |
| --------------------------------- | ------------------------------------------------------------------------------------- |
| Registro de un ejecutor en GitHub | El código del trabajo. El registro es válido para un solo ejecutor y un solo trabajo. |
| Clave de API personal             | La persona que la creó, solo en el momento de crearla                                 |

Las sesiones de desarrollo no reciben ninguna credencial de SandRun. Solo contienen lo que usted copie en ellas o les pase.

SandRun utiliza los dispositivos de OwnSand de la misma organización, por lo que no necesita compartir con él una clave de API de OwnSand.

## Quién puede ver qué

- Todos los miembros de la organización de SandRun pueden ver las solicitudes, los nombres de los repositorios y los trabajos, las etiquetas de las sesiones de desarrollo y los eventos de auditoría.
- Solo el propietario de una sesión de desarrollo puede ejecutar comandos y leer archivos en ella. Esta regla también se aplica a los administradores.
- Los miembros y las claves de API de la organización no pueden ejecutar comandos en los sandboxes de los ejecutores a través de OwnSand. Una persona con acceso de administrador a un dispositivo puede leer el contenido de los sandboxes de ese dispositivo. Conceda este acceso solo a personas a las que usted confiaría todo el trabajo.

## Recomendaciones

1. No guarde credenciales en las plantillas. Cualquier trabajo que use la plantilla podrá leerlas.
2. Establezca plazos de caducidad cortos para las claves de API personales y use una clave por programa.
3. No ejecute trabajos de repositorios públicos a menos que acepte que una bifurcación pueda ejecutar código en sus dispositivos. Consulte [GitHub Actions](/es/guide/sandrun/github-actions).
4. Revise periódicamente los [eventos de auditoría](/es/guide/sandrun/organization).

## Sustituir una credencial

| Credencial            | Pasos                                                                                                                                      |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Clave de API personal | Cree una clave, haga que sus programas la usen y luego revoque la clave anterior. Consulte [Organización](/es/guide/sandrun/organization). |
| GitHub App            | No tiene que hacer nada. SandRun crea un registro nuevo para cada ejecutor.                                                                |

Si se ha filtrado una clave de API personal, revóquela primero. Los programas que la usan dejan de funcionar hasta que les proporcione una clave nueva.

## Acceso a la red

| Desde                      | Hacia                                                                                                  |
| -------------------------- | ------------------------------------------------------------------------------------------------------ |
| Su equipo (CLI, MCP, SDK)  | `https://sandrun.api.delino.io`                                                                        |
| Navegador                  | `https://console.delino.io`, `https://sandrun.api.delino.io` y la página de inicio de sesión de Delino |
| Ejecutor de GitHub Actions | GitHub y los servidores que usan sus trabajos                                                          |

SandRun nunca se conecta directamente a su red. Usa la conexión que abrió el agente de OwnSand del dispositivo.

## Informar de un problema de seguridad

No abra una incidencia pública. [Envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
