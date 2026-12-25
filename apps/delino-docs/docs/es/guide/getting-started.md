# Primeros pasos

Elige el producto para tu tarea y, a continuación, prepara tu cuenta y tu hardware.

## Elegir un producto

| Tarea                                                                                     | Producto                                                                    |
| ----------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Enviar solicitudes a modelos a través de un único endpoint                                | [Delino Gateway](/es/guide/gateway)                                         |
| Crear sandboxes aislados en tus dispositivos                                              | [OwnSand](/es/guide/ownsand)                                                |
| Ejecutar trabajos de CI, agentes de programación o sesiones de desarrollo en dispositivos | Primero [OwnSand](/es/guide/ownsand) y después [SandRun](/es/guide/sandrun) |

## Comprobar los requisitos

| Producto       | Cuenta de Delino | Cuenta de facturación | Otros requisitos                                             |
| -------------- | ---------------- | --------------------- | ------------------------------------------------------------ |
| Delino Gateway | No               | No                    | Un host Linux y una base de datos PostgreSQL                 |
| OwnSand        | Sí               | Sí                    | Un dispositivo compatible con la virtualización por hardware |
| SandRun        | Sí               | A través de OwnSand   | Una organización de OwnSand con al menos un dispositivo      |

[Cuentas y facturación](/es/guide/accounts-billing) describe la cuenta de facturación y los precios.

## Iniciar sesión

1. Abre la [consola de OwnSand](https://ownsand.delino.io) o la [consola de SandRun](https://sandrun.delino.io).
2. Selecciona **Iniciar sesión con Delino**. La misma cuenta funciona en ambas consolas.
3. Crea una organización. Si un administrador te ha invitado, abre en su lugar el enlace de invitación.

## Descargar las herramientas de línea de comandos

Cada herramienta tiene sus propias versiones en GitHub:

- [Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true)
- [CLI de OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true)
- [Agente de dispositivo de OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true)
- [CLI de SandRun](https://github.com/delinoio/mono/releases?q=sandrun-cli&expanded=true)

Descarga el archivo para tu sistema operativo y `SHA256SUMS` de la misma versión. En Linux, comprueba la descarga antes de usarla:

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

## Obtener ayuda

Para informar de un problema, [abre una incidencia en GitHub](https://github.com/delinoio/mono/issues/new). Incluye la versión, el resultado esperado y el resultado real. No incluyas credenciales ni datos privados.
