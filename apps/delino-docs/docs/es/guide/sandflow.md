# SandFlow

SandFlow ejecuta una secuencia de comandos, conversaciones con agentes y decisiones. Use un objetivo cuando quiera que un agente elija el siguiente paso. Use TypeScript cuando necesite un orden específico o una regla de decisión que pueda examinar.

## Ejecutar un primer flujo de trabajo

1. Abra [SandFlow](https://console.delino.io/products/sandflow) para trabajar a título personal o seleccione el equipo en [Delino Console](https://console.delino.io). Solicite al propietario acceso al producto. SandFlow solo inicia ejecuciones si la organización está vinculada a una cuenta de facturación con una suscripción activa y crédito, así que [configure la facturación](/es/guide/accounts-billing#set-up-billing) primero. Cada paso completado correctamente de comando, agente, turno de seguimiento, aprovisionamiento de sandbox, ejecución en sandbox o instantánea cuesta 1 crédito, y el almacenamiento de ejecuciones archivadas cuesta 30 créditos por GiB cada 730 horas. Use un [perfil de sesión de desarrollo de Linux](/es/guide/sandrun/profiles) con capacidad en OwnSand. Para trabajar con agentes, [autorice el perfil y conecte un proveedor](/es/guide/sandcrew/setup).
2. Seleccione **Nuevo**. Asigne un nombre al flujo de trabajo, seleccione el modo de objetivo y elija el perfil y el agente. Introduzca «Indica el sistema operativo del ejecutor» como objetivo y «Usa solo uname -s» como restricción.
3. Deje desactivada la delegación sin supervisión y ambos desencadenadores vacíos. Seleccione **Guardar**. Introduzca `{}` como entrada JSON y seleccione **Iniciar ejecución**.
4. Abra la ejecución, revise el trabajo propuesto y apruebe únicamente el comando esperado. Examine la salida en la cronología. Si rechaza una propuesta, se omite ese lote y se comunica la decisión al gestor.

Solo usted puede acceder al flujo de trabajo, la memoria y el historial en la organización seleccionada. Ni siquiera los administradores del producto tienen acceso. El trabajo se realiza con sus permisos y los dispositivos de la organización. Cerrar la pestaña no detiene la ejecución.

- [Escriba un flujo de trabajo en TypeScript](/es/guide/sandflow/typescript) con decisiones explícitas y pasos en paralelo.
- [Configure los desencadenadores y la memoria](/es/guide/sandflow/triggers) para tareas recurrentes.
- [Examine y recupere ejecuciones](/es/guide/sandflow/runs) sin repetir una acción ya completada.
