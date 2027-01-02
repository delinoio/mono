# Seguridad y datos

Esta página describe qué puede hacer un agente, quién puede cambiar la política, qué almacena BYOA y qué datos salen del equipo del usuario.

## Un agente funciona con los permisos del usuario

- El directorio de trabajo no es un sandbox. Un agente puede leer y modificar todos los archivos a los que el usuario tiene acceso, incluso fuera del directorio.
- Las solicitudes de permiso dependen del agente. [Cada agente realiza algunas acciones sin pedir permiso](/es/guide/byoa/agents#permissions), y las reglas de la configuración del usuario pueden permitir otras más.
- Un agente carga la configuración del proyecto en el directorio de trabajo, por ejemplo, los hooks, las instrucciones y los servidores de herramientas. Por lo tanto, un proyecto de otra persona puede cambiar lo que hace el agente. Abra solo proyectos en los que confíe.
- La aprobación automática elimina las solicitudes de confirmación. En el caso de Codex, también elimina su sandbox.

Si necesita ejecutar un agente con contenido en el que no confía, use una máquina virtual, por ejemplo, un sandbox de [OwnSand](/es/guide/ownsand).

## Los límites dentro de una aplicación

| Componente    | Puede hacer                                                                                                                                                                         | No puede hacer                                                                  |
| ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| Código Rust   | Seleccionar el ejecutable de `byoa`, los ejecutables de los agentes y los directorios permitidos. Habilitar la aprobación automática o las opciones de reglas permanentes de Codex. | Se considera de confianza. BYOA no le impone límites.                           |
| Contenido web | Enumerar los agentes, iniciar y cerrar sesión, iniciar ejecuciones en los directorios permitidos, responder a las solicitudes de permiso y cancelar ejecuciones.                    | Seleccionar un ejecutable, sus argumentos o su entorno, ni cambiar la política. |
| Otra ventana  | Usar su propia conexión si tiene el permiso `byoa:default`.                                                                                                                         | Usar la conexión de la primera ventana.                                         |

`byoa` vuelve a comprobar la política en cada ejecución. La conexión solo usa stdin y stdout. BYOA no abre ningún puerto de red.

El contenido web responde a las solicitudes de permiso. El código inyectado en el contenido web puede seleccionar cualquier opción que ofrezca BYOA. BYOA ofrece opciones de reglas permanentes de Codex solo si la aplicación anfitriona en Rust llama a `allow_codex_persistent_rules()`. En ese caso, un script inyectado puede aprobar permanentemente un prefijo de comandos. La regla guardada se aplica a todas las sesiones y proyectos de Codex, incluso a comandos con argumentos adicionales. La regla sigue vigente después de que terminan la ejecución y la aplicación. Proteja el contenido web igual que protege su código Rust.

- No cargue contenido remoto en una ventana con el permiso `byoa:default`.
- Configure una política de seguridad de contenido.
- Muestre el texto de un agente como texto sin formato. Si renderiza Markdown, no permita HTML sin procesar.
- No permita que el contenido web envíe una ruta que su código Rust autorice después.

## Inicios de sesión y credenciales

- El inicio de sesión se realiza en el programa del proveedor. El agente almacena su credencial en su propia ubicación.
- BYOA nunca lee, almacena, devuelve ni registra tokens ni claves de API. Ningún mensaje tiene un campo para credenciales.
- La página de inicio de sesión y el código de dispositivo se envían a la interfaz de usuario porque el usuario los necesita. No los escriba en ningún registro.
- BYOA usa la sesión que el agente ya tiene iniciada. Cerrar sesión en su aplicación cierra la sesión en todos los programas.

Para sustituir una credencial, cierre sesión y vuelva a iniciarla con BYOA o con el agente. Para sustituir una clave de API, cámbiela en la configuración del agente. Si sospecha que se ha filtrado una credencial, revóquela en su cuenta del proveedor.

## Qué se almacena

| Datos                                       | Ubicación                      |
| ------------------------------------------- | ------------------------------ |
| Credenciales, ajustes y reglas de un agente | Los directorios del agente     |
| Sesiones con instrucciones y respuestas     | Los directorios del agente     |
| El agente seleccionado y los ID de sesión   | Su aplicación, si los almacena |
| Datos de BYOA                               | Ninguna                        |

Para eliminar una sesión, use el agente.

## Qué datos salen del equipo

- El agente envía instrucciones, contenido de archivos y resultados de comandos a su proveedor de modelos. Se aplican las condiciones y la configuración de datos que el usuario tenga con ese proveedor.
- `byoa` no establece ninguna conexión de red por sí mismo. Delino no recibe instrucciones, datos de uso ni informes de errores.
- El agente puede usar la red para sus propios fines, por ejemplo, para actualizaciones, búsquedas web y servidores de herramientas.

## Registros

`byoa` escribe su registro únicamente en stderr. En una aplicación Tauri, el plugin envía las líneas al suscriptor de `tracing` de su aplicación.

El registro contiene los ID de las solicitudes, los nombres de las solicitudes y de los agentes, los códigos de error, las duraciones, los ID de los procesos, los códigos de salida, las versiones de los agentes y el nombre y la versión de su aplicación. No contiene instrucciones, respuestas, comandos, rutas, nombres de cuentas, páginas de inicio de sesión ni credenciales.

`byoa` descarta la salida stderr de los agentes porque puede contener instrucciones y rutas.

## Verificar una descarga

Cada versión incluye un archivo `SHA256SUMS`. Los ejecutables de macOS están firmados y notarizados. Los ejecutables de Windows no están firmados, así que compare la suma de comprobación:

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

Los paquetes de npm incluyen información de procedencia que usted puede verificar con `npm audit signatures`.

## Lista de comprobación para publicar una versión

- `command_path` selecciona el ejecutable de `byoa` que usted distribuye.
- La política solo permite los directorios que ha seleccionado el usuario.
- La aprobación automática está desactivada o el usuario debe activarla y ve una advertencia.
- Si la política de Rust habilita las opciones de reglas permanentes de Codex, muestre el alcance completo de cada regla antes de la aprobación.
- `byoa:default` solo se incluye en la capacidad de las ventanas con contenido propio.
- La aplicación explica que el agente usa el plan del usuario.
- El paquete contiene los [archivos de licencia](/es/guide/byoa/distribution#configure-the-bundle).
- Usted ha leído las [condiciones del proveedor](/es/guide/byoa/agents#vendor-terms) de cada agente.

## Informar de un problema de seguridad

No informe de un problema de seguridad en público. [Envíe un informe privado en GitHub](https://github.com/delinoio/mono/security/advisories/new).
