# Configurar un equipo

Use **Mi equipo** en macOS o Windows para ejecutar tareas con o sin chat. Elija **Solo chatear** si no puede ejecutar un sistema Linux invitado o si este equipo ya pertenece a otra organización. Esta opción no afecta al servicio de OwnSand existente ni a sus trabajos. La aplicación para Linux no tiene **Mi equipo**. Ofrece chat, recuerdos, tareas y resúmenes, pero no puede configurar un equipo.

## Preparar la organización

1. Inicie sesión en [Delino Console](https://console.delino.io). Elija la organización cuyos dispositivos deban ejecutar los trabajos. Otros miembros de OwnSand también pueden usar esa capacidad.
2. Compruebe que tiene acceso a OwnSand, SandRun y SandCrew en esa organización. SandRun [usa los dispositivos de OwnSand de la organización](/es/guide/sandrun/ownsand-link), por lo que no es necesario conectar los dos. La configuración no crea ningún equipo de trabajo.
3. Pida al propietario que [vincule la cuenta de facturación](/es/guide/accounts-billing#set-up-billing). Compruebe la suscripción y verifique que el saldo sea positivo en [Delino Accounts](https://accounts.delino.io). El dispositivo debe registrarlo un propietario o administrador de OwnSand.

## Probar el equipo

Seleccione la organización de forma explícita. Instale o repare OwnSand cuando se le solicite. Revise los límites antes de aceptarlos. Los valores predeterminados para un dispositivo nuevo son dos vCPU, 4096 MiB de memoria y 32 GiB de disco. Durante la configuración, se prepara la imagen de Linux y se inicia un sandbox temporal en este equipo. Espere a que finalice la prueba.

La configuración usa el perfil de sesión de desarrollo de Linux `lino-assistant`, con acceso de red saliente y sin límite de duración. La configuración autoriza `lino-assistant` automáticamente en SandCrew si usted tiene permiso; de lo contrario, pida a un propietario o administrador de SandCrew que lo autorice. Conecte su propia [credencial de agente](/es/guide/sandcrew/setup) en SandCrew. Si la configuración se detiene, compruebe la organización seleccionada, el estado del dispositivo, la imagen y el perfil antes de volver a intentarlo. No sustituya el registro de un dispositivo ajeno a esta configuración.

## Pausar o eliminar

Pause el dispositivo para impedir que reciba nuevos trabajos, no para detener una [tarea específica](/es/guide/lino/tasks). De forma predeterminada, OwnSand sigue en ejecución al eliminar Lino. Antes de desinstalar el servicio, revise los trabajos y los datos locales afectados y confirme la desinstalación solo si tiene intención de eliminarlos.
