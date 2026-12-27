# Configurar SandCrew

Use la misma organización para el dispositivo, el perfil de ejecutor y la sesión. SandCrew solicita a SandRun una sesión de desarrollo. SandRun utiliza la capacidad de OwnSand sin que ningún miembro tenga que copiar una clave de API de OwnSand.

## Preparar la organización

1. En la [consola de Delino](/es/guide/getting-started/console), seleccione su organización personal o cree un equipo. El propietario concede acceso a **SandCrew** a cada usuario. Conceda permisos de administrador del producto a quienes gestionen la configuración de SandCrew. Los usuarios de las sesiones no necesitan permiso para consultar los dispositivos del equipo.
2. Pida a un administrador de OwnSand que [vincule la cuenta de facturación y añada un dispositivo](/es/guide/ownsand/quickstart). Compruebe que el dispositivo esté en línea y tenga capacidad para el sistema invitado que necesita.
3. En SandRun, [cree un perfil de ejecutor](/es/guide/sandrun/profiles) para **Sesión de desarrollo** con Linux o macOS como sistema invitado y sin límite máximo de duración. Los sistemas invitados Windows no admiten la configuración de red necesaria, que solo permite conexiones salientes. Un perfil de GitHub Actions no puede ejecutar una sesión.
4. Como propietario o administrador de SandCrew, abra **Configuración de la organización** en SandCrew. En **Perfiles de ejecutor permitidos**, seleccione el perfil y guarde los cambios. De forma predeterminada, no se permite ningún perfil.

## Conectar un agente

En **Configuración**, añada [su credencial del proveedor](/es/guide/sandcrew/secrets) o pida a un administrador de SandCrew que configure una credencial compartida en **Configuración de la organización**. Abra **Nueva sesión** y seleccione ese proveedor. Compruebe que el perfil esté disponible y que el formulario ya no le solicite una credencial.

Delino no cobra por separado el uso de SandCrew. La organización paga por el [uso de OwnSand](/es/guide/accounts-billing/prices). Consulte las condiciones de la cuenta del proveedor que utilice para conocer los costes de los modelos.

## Establecer límites de inactividad y retención

En **Configuración de la organización**, establezca el tiempo de espera antes de la pausa en un número entero de minutos entre 1 y 1440 (10 de forma predeterminada). Establezca el período de retención de las sesiones en pausa en un número entero de días entre 1 y 365 (30 de forma predeterminada) o seleccione **Sin límite**. El tiempo de espera empieza a contar cuando el agente queda a la espera de instrucciones, no mientras trabaja.

Acortar el período de retención puede hacer que una pausa en curso termine antes. Ampliarlo no necesariamente pospone la fecha y hora de eliminación que ya se muestran. Consulte la lista de sesiones y [guarde su trabajo antes de ese momento](/es/guide/sandcrew/sessions).
