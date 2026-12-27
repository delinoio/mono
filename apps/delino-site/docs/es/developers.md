---
title: Desarrolladores
description: Ejecute puertas de enlace de IA, entornos aislados de máquinas virtuales privadas, colas de CI y agentes de programación de escritorio en su propio hardware.
sidebar: false
outline: false
---

# Ejecute cargas de trabajo de IA, entornos aislados y CI en su propio hardware

Utilice cada herramienta de Delino por separado o combínelas para crear una infraestructura de ejecución privada bajo el control de su equipo.

[Leer la documentación](https://docs.delino.io) · [GitHub](https://github.com/delinoio)

## Productos

### Delino Gateway

Ofrezca a sus aplicaciones un único punto de conexión para sus proveedores de modelos. Gestione los alias de modelos, las claves de los espacios de trabajo, la rotación de credenciales, los presupuestos y la visibilidad de las solicitudes sin modificar sus aplicaciones. Disponible como versión preliminar de desarrollo autoalojada bajo la licencia Apache 2.0 y como versión preliminar alojada (Gateway Cloud).

[Leer la guía de Delino Gateway](https://docs.delino.io/guide/gateway)

### OwnSand

Convierta sus equipos Linux, macOS y Windows en una nube privada de entornos aislados. Cada entorno se ejecuta como una máquina virtual aislada cuyo disco permanece en su dispositivo. Gestione los dispositivos y los entornos aislados desde la consola web, la CLI de Delino o los SDK de TypeScript y Go.

[Leer la guía de OwnSand](https://docs.delino.io/guide/ownsand)

### SandRun

Ejecute trabajos de GitHub Actions y sesiones de desarrollo interactivas desde una única cola con prioridades en sus dispositivos OwnSand. Cada trabajo o sesión recibe un nuevo entorno aislado de máquina virtual que se elimina automáticamente al finalizar la tarea.

[Leer la guía de SandRun](https://docs.delino.io/guide/sandrun)

### BYOA by Delino

Integre agentes de programación —como OpenAI Codex, Claude Code, Grok Build, Google Antigravity CLI y OpenCode— en aplicaciones de escritorio de Tauri. Cada usuario ejecuta el agente con sus propias credenciales y su propio plan mediante el comando `byoa`, el complemento de Tauri y los componentes de React.

[Leer la guía de BYOA](https://docs.delino.io/guide/byoa)

## Cómo funcionan los productos en conjunto

- **Delino Gateway** funciona de forma independiente. Una puerta de enlace autoalojada no requiere una cuenta de Delino.
- **OwnSand** funciona de forma independiente con su cuenta de Delino, una organización, una cuenta de facturación y al menos un dispositivo registrado.
- **SandRun** se basa en OwnSand para que los trabajos de CI y las sesiones de desarrollo compartan una única cola y los mismos equipos.
- **BYOA by Delino** funciona de forma independiente y no requiere una cuenta de Delino.

## Licencias transparentes

Todo el código fuente se encuentra en [delinoio/mono](https://github.com/delinoio/mono).

| Componente                                                                                    | Licencia                                   |
| --------------------------------------------------------------------------------------------- | ------------------------------------------ |
| Delino Gateway, CLI de Delino, SDK, BYOA y consolas web                                       | Licencia Apache 2.0                        |
| Planos de control alojados, agente de dispositivo y asistente del sistema invitado de OwnSand | Functional Source License (`FSL-1.1-ALv2`) |

Cada versión publicada bajo la licencia `FSL-1.1-ALv2` pasa a regirse por la licencia Apache 2.0 dos años después de su lanzamiento.

¿Busca un asistente personal de IA para sus notas, enlaces y tareas de supervisión cotidianas? [Conozca Lino](/es/lino) o consulte [Privacidad y hardware](/es/privacy) para saber dónde se almacenan los datos.
