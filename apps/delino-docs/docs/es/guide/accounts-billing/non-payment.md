# Cuando se agota el crédito

Una organización de OwnSand necesita vincularse a una cuenta de facturación con una suscripción activa y un saldo superior a 0 créditos. Si falta alguno de estos requisitos, OwnSand restringe la organización en dos fases y retira las restricciones cuando se resuelve el problema de facturación.

## Fases

| Fase           | Inicio                                                                                                   | Efecto                                                                                                                                                   |
| -------------- | -------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Bloqueada**  | De inmediato                                                                                             | OwnSand rechaza nuevos sandboxes, grupos en espera (warm pools), instantáneas, plantillas y dispositivos. Los sandboxes en ejecución siguen funcionando. |
| **Suspendida** | 3 días después de que comience el bloqueo, o de inmediato si se vuelve a desvincular en menos de 30 días | OwnSand también pausa los sandboxes en ejecución y rechaza los comandos y las transferencias de archivos.                                                |

Esta tabla muestra lo que usted puede hacer en cada fase:

| Acción                                                                                        | Bloqueada | Suspendida |
| --------------------------------------------------------------------------------------------- | --------- | ---------- |
| Crear o reanudar un sandbox                                                                   | No        | No         |
| Crear un grupo en espera (warm pool) o aumentar su tamaño objetivo                            | No        | No         |
| Crear o exportar una instantánea, crear una plantilla                                         | No        | No         |
| Crear un token de registro, aprobar un registro desde el navegador o registrar un dispositivo | No        | No         |
| Ejecutar un comando, leer o escribir un archivo                                               | Sí        | No         |
| Pausar un sandbox                                                                             | Sí        | Sí         |
| Listar y consultar recursos                                                                   | Sí        | Sí         |
| Eliminar sandboxes, instantáneas y plantillas, retirar dispositivos                           | Sí        | Sí         |
| Cambiar la cuenta de facturación vinculada, transferir o eliminar la organización             | Sí        | Sí         |

- Una organización nueva sin cuenta de facturación queda bloqueada desde su creación y se suspende 3 días después.
- Si se vuelve a desvincular una cuenta de facturación antes de que pasen 30 días desde la última desvinculación, la organización se suspende de inmediato. En los demás casos, una organización al día con sus pagos dispone de 72 horas antes de la suspensión.
- Si usted desvincula la cuenta de facturación o vincula otra que tampoco tiene crédito, el plazo de 3 días no se reinicia.
- Un sandbox en pausa conserva su disco. Si tiene un tiempo de vida máximo, el tiempo sigue corriendo y OwnSand elimina el sandbox cuando se agota.
- OwnSand no elimina las instantáneas exportadas por falta de pago. Su almacenamiento sigue generando costes y aumenta la deuda. Elimine las instantáneas que no necesite.
- Un dispositivo sin conexión pausa sus sandboxes cuando vuelve a conectarse.

SandRun no puede iniciar ejecutores durante estas fases. Las nuevas solicitudes permanecen en la cola y se inician cuando usted resuelve el problema de facturación, a menos que antes se agote su tiempo máximo de espera en la cola.

## SandRun, SandFlow y Gateway Cloud {#shared-services}

Estos servicios comparten con OwnSand la misma [vinculación con una cuenta de facturación](/es/guide/accounts-billing#set-up-billing). Mientras esa cuenta esté bloqueada o suspendida, o si no hay ninguna cuenta vinculada, no inician nuevos trabajos de pago:

- SandRun no registra nuevos ejecutores de GitHub Actions. Los ejecutores ya registrados pueden seguir aceptando trabajos.
- SandFlow rechaza las ejecuciones nuevas y aplaza la ejecución.
- Gateway Cloud rechaza las nuevas solicitudes de modelos alojados.

Puede seguir consultando los resultados y el historial, cancelar trabajos y limpiar recursos.

## Consultar el estado

- **Consola de OwnSand:** Todos los miembros ven un aviso con el motivo y la fecha y hora de la suspensión.
- **Delino Accounts:** En **Organizaciones** se muestra el estado **Activo**, **Bloqueado** o **Suspendido** de cada organización, con el motivo **Sin suscripción activa** o **Sin crédito disponible**.
- **Correo electrónico:** El propietario y los administradores de la cuenta de facturación reciben un correo cuando se bloquea una organización y otro cuando se suspende. Si la organización no tiene una cuenta de facturación, no se envía ningún correo. Los propietarios y administradores que hayan desactivado los [avisos de facturación](/es/guide/accounts-billing/credit#emails) no reciben estos correos.
- **Línea de comandos:** Ejecute `delino ownsand billing status`. Indique el ID de la organización en `OWNSAND_ORG` o `--org`. El comando usa la clave de API de `OWNSAND_API_KEY` si la define. En caso contrario, usa el inicio de sesión de `delino login`.

Si la organización está bloqueada, el comando muestra una salida como esta:

```text
organization: 0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b
status: blocked
reason: blocked
billing account: linked
```

También muestra el inicio del bloqueo y la fecha y hora de la suspensión. Si no hay ninguna cuenta de facturación vinculada, el motivo es `account-required`.

## Recuperar el acceso {#recover}

1. Consulte el motivo en el aviso de la consola de OwnSand.
2. Solucione el problema:

   | Motivo                                         | Solución                                                                                                                                                                                            |
   | ---------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
   | No hay ninguna cuenta de facturación vinculada | El propietario de la organización [vincula una cuenta de facturación](/es/guide/accounts-billing#set-up-billing).                                                                                   |
   | Sin suscripción o **Cancelada**                | Un propietario o administrador de la cuenta de facturación [inicia la suscripción](/es/guide/accounts-billing/credit#start).                                                                        |
   | **Suscripción inactiva**                       | Ha fallado el pago de una renovación. [Corrija el método de pago](/es/guide/accounts-billing/credit#payment-method) y espere a que Paddle cobre el importe.                                         |
   | El saldo es de 0 créditos o menos              | [Añada crédito](/es/guide/accounts-billing/credit#top-up) hasta que el saldo sea superior a 0 créditos. El crédito se aplica primero a la deuda, así que compre un importe superior al de la deuda. |

3. Espere unos minutos. OwnSand comprueba el estado de la facturación cada minuto.

A continuación, OwnSand retira las restricciones y reanuda los sandboxes que puso en pausa por falta de pago. No reanuda los sandboxes que haya puesto en pausa usted. Los sandboxes que hayan alcanzado su tiempo de vida máximo durante ese periodo se eliminan.

## Evitar interrupciones

- Active la [recarga automática](/es/guide/accounts-billing/credit#automatic-top-up) con un límite mensual superior a su consumo habitual.
- Si no utiliza la recarga automática, configure la alerta de saldo bajo con un umbral equivalente al coste de unos días de uso.
- Añada a otra persona como administradora de la cuenta de facturación para que más de una persona reciba los correos y pueda pagar.
- Antes de transferir la propiedad de una organización, prepare una cuenta de facturación para el nuevo propietario. Desvincule la cuenta de facturación antes de transferir o eliminar un equipo.

## Siguientes pasos

- En [Solución de problemas de facturación](/es/guide/accounts-billing/troubleshooting) encontrará la lista de mensajes de error.
