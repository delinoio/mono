# Precios y uso

OwnSand cobra por cuatro tipos de uso. En esta página encontrará los precios, cómo se contabiliza el uso, algunos ejemplos y dónde consultar el uso mensual. 1 USD antes de impuestos equivale a 1.000 créditos.

## Precios {#prices}

| Uso                            | Precio                               | Qué se contabiliza                                                                          |
| ------------------------------ | ------------------------------------ | ------------------------------------------------------------------------------------------- |
| Tráfico saliente del relé      | 90 créditos por GiB                  | Datos que el relé de Delino envía a su equipo o a un dispositivo                            |
| Almacenamiento de instantáneas | 30 créditos por GiB al mes           | Instantáneas exportadas, con un mínimo de 24 horas por exportación                          |
| Llamadas a la API de clase A   | 4500 créditos por millón de llamadas | Llamadas que inician un comando, leen o escriben un archivo, o crean o modifican un recurso |
| Llamadas a la API de clase B   | 360 créditos por millón de llamadas  | Llamadas que solo obtienen o enumeran recursos, como dispositivos y sandboxes               |

Un GiB equivale a 1.073.741.824 bytes. Un mes de almacenamiento equivale a 730 horas. Los precios no incluyen impuestos.

Los siguientes conceptos no tienen coste:

- Los dispositivos, los miembros y el tiempo de ejecución de los sandboxes
- Los datos que se transfieren directamente entre su equipo y un dispositivo
- Los discos de los sandboxes y las instantáneas que permanecen en un dispositivo
- La conexión entre el agente de un dispositivo y OwnSand

### Servicios compartidos de la organización

- SandRun cobra 5 créditos cuando se inicia un trabajo de CI en un ejecutor de SandRun, incluso si el trabajo falla. Los trabajos en cola y los ejecutores inactivos no consumen créditos por trabajos. El uso de OwnSand se sigue contabilizando por separado.
- SandFlow cobra 1 crédito por cada paso completado correctamente de comando, agente, mensaje de seguimiento, aprovisionamiento de sandbox, ejecución en sandbox (incluidos los códigos de salida distintos de cero) o instantánea. La espera, las aprobaciones, las lecturas y escrituras de archivos, las operaciones de pausa, reanudación y liberación, los intentos fallidos y la reproducción son gratuitos.
- Gateway Cloud cobra 0,1 créditos por cada solicitud a un modelo que se completa correctamente, es decir, 1000 créditos por 10 000 solicitudes. Si se recurre a una alternativa, la solicitud solo se contabiliza una vez. Las solicitudes simuladas y las consultas del estado de los lotes son gratuitas. Usted paga a los proveedores de modelos por separado. Delino no cobra por una puerta de enlace que usted aloje.
- SandFlow cobra 30 créditos por GiB por cada 730 horas de almacenamiento de historiales de ejecución en R2. El almacenamiento se contabiliza cada 5 minutos a partir del momento en que SandFlow verifica el archivo de una ejecución completada correctamente o cancelada. No se cobra por almacenar los historiales que aún se encuentran en la base de datos ni las transcripciones de los chats de SandCrew.

No hay plan gratuito ni periodo de prueba.

La cuenta de facturación también necesita la [suscripción de $10 al mes](/es/guide/accounts-billing/credit), que añade hasta 10.000 créditos con cada pago.

## Cómo se contabiliza el uso

### Tráfico saliente del relé

OwnSand conecta su equipo directamente al dispositivo cuando la red lo permite. En caso contrario, los datos pasan por el relé, que contabiliza los datos que envía:

- A su equipo: la salida de los comandos y los archivos que usted lee.
- Al dispositivo: los archivos que usted escribe.

La entrada de los comandos no se contabiliza. Una pequeña parte de lo contabilizado son datos de protocolo. Si usted selecciona el relé con `--transport relay` u `OWNSAND_TRANSPORT=relay`, se contabilizan todos estos datos.

### Almacenamiento de instantáneas

Cuando se completa una exportación, OwnSand cobra las primeras 24 horas de almacenamiento a partir del intervalo de 5 minutos en el que se realizó la exportación. Eliminar la instantánea antes de que transcurran esas 24 horas no reduce el cargo. Por ejemplo, una exportación de 100 GiB cuesta unos 99 créditos aunque elimine la instantánea al cabo de una hora. Después de las primeras 24 horas, OwnSand mide el tamaño almacenado cada 5 minutos hasta que se elimina la instantánea. El almacenamiento se sigue contabilizando mientras una organización está bloqueada o suspendida.

### Llamadas a la API

La consola de OwnSand, la herramienta de línea de comandos, los SDK y SandRun realizan llamadas a la API de OwnSand. Solo se contabilizan las llamadas que se completan correctamente. Las llamadas que OwnSand rechaza no tienen coste.

| Acción                                                                                                                                                                                                 | Llamadas                                                               |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------- |
| Crear, eliminar, pausar o reanudar un sandbox                                                                                                                                                          | 1 de clase A por acción                                                |
| Crear, actualizar o eliminar un grupo en espera (warm pool)                                                                                                                                            | 1 de clase A por acción                                                |
| Crear, eliminar o exportar una instantánea, crear o eliminar una plantilla                                                                                                                             | 1 de clase A por acción                                                |
| Registrar o eliminar un dispositivo, aprobar un registro desde el navegador, cambiar los límites de un dispositivo, crear o revocar un token o una clave de API, invitar a un miembro o cambiar un rol | 1 de clase A por acción                                                |
| Obtener o enumerar sandboxes, grupos en espera (warm pools), instantáneas, dispositivos, sesiones de registro desde el navegador, miembros o claves                                                    | 1 de clase B por llamada o página de resultados                        |
| Abrir una conexión directa a un sandbox                                                                                                                                                                | 1 de clase A y 1 de clase B                                            |
| Ejecutar comandos o transferir archivos a través de una conexión directa abierta                                                                                                                       | Ninguna                                                                |
| Ejecutar un comando o leer un archivo a través del relé                                                                                                                                                | 1 de clase A para autorizar la operación y 1 de clase A para iniciarla |
| Escribir un archivo a través del relé                                                                                                                                                                  | 1 de clase A para autorizar la operación y 1 de clase A por cada MiB   |

- Cada ejecución de `delino ownsand sandbox exec`, `delino ownsand file read` u `delino ownsand file write` abre una conexión nueva. Un programa que utiliza un SDK puede usar una misma conexión para muchos comandos.
- Si falla una conexión directa y se utiliza el relé, también se contabilizan las llamadas del intento fallido.
- Las operaciones prolongadas a través del relé generan llamadas adicionales de clase A, porque OwnSand abre un nuevo flujo de datos aproximadamente cada 14 minutos.
- Las siguientes llamadas no tienen coste: crear una organización, enumerar sus organizaciones, aceptar una invitación y consultar o cambiar la vinculación de facturación.

### Redondeo

OwnSand contabiliza los bytes y las llamadas de forma exacta en periodos de 5 minutos. Para cada periodo, calcula el coste de cada tipo de uso y lo redondea al alza una sola vez al siguiente múltiplo de 0,001 créditos. En un mes, este redondeo añade menos de 10 créditos por cada tipo de uso de una organización.

## Ejemplos

### Un equipo pequeño con una instantánea exportada

Los costes del ejemplo se redondean al crédito más cercano. En un mes de 30 días, una organización transfiere 25 GiB a través del relé, almacena una instantánea de 100 GiB durante todo el mes y realiza 200.000 llamadas de clase A y 1.000.000 de llamadas de clase B.

| Uso                            | Cálculo                         | Coste             |
| ------------------------------ | ------------------------------- | ----------------- |
| Tráfico saliente del relé      | 25 × 90 créditos                | 2250 créditos     |
| Almacenamiento de instantáneas | 100 × (720 ÷ 730) × 30 créditos | 2959 créditos     |
| Llamadas a la API de clase A   | 0,2 × 4500 créditos             | 900 créditos      |
| Llamadas a la API de clase B   | 1 × 360 créditos                | 360 créditos      |
| **Total**                      |                                 | **6469 créditos** |

Los 10.000 créditos del pago de la suscripción cubren este uso.

### Un archivo grande a través del relé

Usted escribe un archivo de 10 GiB en un sandbox y no es posible establecer una conexión directa.

- Tráfico saliente del relé: 10 × 90 créditos = 900 créditos
- Llamadas de clase A: unas 10.241 llamadas, que cuestan aproximadamente 46 créditos

Si es posible establecer una conexión directa, el coste es inferior a 0,01 créditos, porque solo se contabilizan las llamadas para abrir la conexión.

### Una instantánea que usted conserva durante 10 días

Usted exporta una instantánea de 100 GiB y la elimina al cabo de 10 días: 100 × (240 ÷ 730) × 30 créditos ≈ 986 créditos.

## Consultar el uso de un mes {#monthly-usage}

Todos los miembros de la cuenta de facturación pueden consultar el uso de todas las organizaciones vinculadas:

1. En [Delino Accounts](https://accounts.delino.io), abra la cuenta de facturación y, a continuación, **Uso**.
2. Seleccione el mes con las flechas. Con **Mes actual** vuelve al mes en curso. Cada mes empieza y termina a medianoche UTC.

La tabla muestra el servicio, la organización, el tipo de uso, la cantidad y el coste, y la página muestra el total del mes. El tráfico saliente del relé se expresa en bytes y el almacenamiento de instantáneas en bytes-segundo. Para convertir bytes-segundo a GiB-mes, divida la cifra entre 2.821.793.513.472.000.

En la misma página, **Historial del saldo** muestra todos los cambios del saldo, del más reciente al más antiguo: cargos por uso, pagos, crédito caducado y reembolsos.

Los propietarios y administradores de una organización de OwnSand también pueden consultar el uso de su organización durante el mes en curso:

- En la [consola de OwnSand](https://console.delino.io/products/ownsand), abra **Configuración** y, a continuación, **Facturación y uso**. Esta página muestra los datos en GiB y GiB-mes.
- El comando `delino ownsand billing status` muestra si la organización está autorizada, bloqueada o suspendida. Si usted utiliza una clave de API, no muestra el saldo ni el uso.

Todavía no se incluye el uso de los últimos 10 minutos aproximadamente. El saldo y los costes se muestran en créditos exactos con hasta tres decimales.

Los mismos tipos de uso reciben nombres distintos en las herramientas:

| Delino Accounts                    | Consola de OwnSand                       | `delino ownsand billing status` |
| ---------------------------------- | ---------------------------------------- | ------------------------------- |
| **Tráfico saliente del relé**      | **Tráfico saliente del relé**            | `relay egress`                  |
| **Almacenamiento de instantáneas** | **Almacenamiento de instantáneas en R2** | `R2 storage`                    |
| **Llamadas a la API de clase A**   | **RPC de clase A**                       | `Class A RPCs`                  |
| **Llamadas a la API de clase B**   | **RPC de clase B**                       | `Class B RPCs`                  |

## Reducir el coste

- Permita las conexiones directas entre sus equipos y los dispositivos. La [guía de OwnSand](/es/guide/ownsand) describe la red.
- Elimine las instantáneas exportadas que no necesite. Las instantáneas que permanecen en un dispositivo no tienen coste.
- En sus programas, use una misma conexión para muchos comandos y evite listar recursos en un bucle rápido.

## Próximos pasos

- [Configurar la recarga automática](/es/guide/accounts-billing/credit#automatic-top-up).
- [Cuando se agota el crédito](/es/guide/accounts-billing/non-payment).
