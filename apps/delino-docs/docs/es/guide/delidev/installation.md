# Instalar y actualizar DeliDev

Abra la página de [versiones de DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true). Elija una versión publicada con la etiqueta `@apps/delidev@<version>`. Descargue el instalador y el archivo `SHA256SUMS` de esa versión. [Compruebe la suma de verificación](/es/guide/getting-started/downloads#check) con el nombre del archivo del instalador antes de abrirlo.

## Elegir un instalador de escritorio

- **macOS:** Elija la imagen de disco `arm64` para equipos con chip de Apple o `x64` para equipos con procesador Intel. Abra el archivo `.dmg`, copie DeliDev en la carpeta Aplicaciones y abra la copia. El archivo `.app.tar.gz` es para las actualizaciones. DeliDev requiere macOS 13 o posterior.
- **Windows x64:** Ejecute el instalador cuyo nombre termina en `setup.exe`. La instalación se realiza para su cuenta de usuario sin necesidad de permisos de administrador.
- **Linux x64:** Abra el archivo `.deb` o `.rpm` con su gestor de paquetes. Si prefiere una copia independiente, descargue el archivo AppImage, márquelo como ejecutable en las propiedades del archivo y ábralo.

Las versiones para dispositivos móviles están destinadas a pruebas internas. Estos archivos de escritorio no se pueden instalar en un teléfono.

## Actualizar la aplicación

Al iniciarse, las aplicaciones para macOS y Windows y la versión AppImage buscan una actualización, la descargan y verifican su firma. Cierre la aplicación para instalar una actualización verificada y vuelva a abrirla para ejecutar la nueva versión. En macOS, necesita permisos de escritura tanto en la aplicación como en la carpeta que la contiene. De lo contrario, instale manualmente la nueva imagen de disco.

Para las instalaciones con paquetes Debian y RPM, descargue y verifique el nuevo paquete y, a continuación, instálelo con el gestor de paquetes. Compruebe la versión en **Configuración** después de reiniciar la aplicación.
