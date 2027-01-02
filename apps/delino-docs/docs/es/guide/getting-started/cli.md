# Delino CLI

[Descargue y verifique el ejecutable](/es/guide/getting-started/downloads) y, a continuación, abra una nueva terminal. Estos comandos no requieren credenciales:

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## Elija la clave adecuada para la tarea

- Los [comandos de OwnSand](/es/guide/ownsand/cli#sign-in) utilizan una clave personal o de organización en `OWNSAND_API_KEY`. Asigne a `OWNSAND_ORG` el ID de la organización, no el nombre que aparece en su URL. Pruebe la configuración con `delino ownsand device list`.
- Los [comandos de SandRun](/es/guide/sandrun/cli) utilizan una clave personal en `SANDRUN_API_KEY` para las sesiones de desarrollo. Asigne a `SANDRUN_ORG` el ID de la organización. Pruebe la configuración con `delino sandrun session profiles`. Utilice la consola para las tareas de administración.
- Los [comandos de SandCrew](/es/guide/sandcrew) utilizan `SANDCREW_API_KEY` y `SANDCREW_ORG`.
- Los [comandos de SandFlow](/es/guide/sandflow) utilizan `SANDFLOW_API_KEY` y `SANDFLOW_ORG`.
- El [servidor MCP de Delino](/es/guide/sandrun/mcp) (`delino mcp`) da servicio a Gateway (de solo lectura de forma predeterminada) y a los servicios Sand configurados. Utiliza la clave de API de cada servicio (o `delino login` para los servicios Sand y las credenciales de Gateway para Gateway) y admite `delino mcp install` para registrar los clientes compatibles.

No pegue ninguna clave en la línea de comandos. [Léala sin mostrarla en pantalla](/es/guide/getting-started/downloads#access) o proporciónela a través del almacén de secretos de su sistema de automatización. La clave de un producto no autoriza el acceso a otro producto.

## Comandos compartidos

`delino login` requiere un inquilino y una aplicación registrados. Los archivos publicados no incluyen ningún registro predeterminado. Si aparece un error que indica que falta el endpoint del inquilino o el ID de la aplicación, utilice una clave o [Delino Console](/es/guide/getting-started/console).

Cuando dispone de un inquilino y una aplicación de Logto registrados, `DELINO_LOGTO_ENDPOINT` y `DELINO_LOGTO_APP_ID` determinan qué registro se utiliza. Siga las instrucciones de `delino login` para iniciar sesión en el navegador. `delino whoami` lee los datos de inicio de sesión guardados sin conectarse a la red. No comprueba ninguna clave de API ni los permisos de acceso actuales. `delino logout` elimina los datos de inicio de sesión e intenta revocar la sesión. No revoca las claves de API. Revóquelas en el producto que las emitió.

Para los scripts, pruebe `delino version --output json`. Los comandos compartidos admiten las opciones `--output text` o `--output json`, `--no-color`, `--verbose` y `--help` después del nombre del comando. Los resultados se envían a la salida estándar. Las solicitudes de entrada, las advertencias y los errores se envían a la salida de error estándar. Los códigos de salida son 0 para indicar éxito, 1 para indicar un fallo, 2 para indicar un uso incorrecto y 130 para indicar una interrupción. Los comandos de cada producto tienen sus propias opciones y códigos de salida.
