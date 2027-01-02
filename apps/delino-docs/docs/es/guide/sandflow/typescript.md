# Flujos de trabajo de TypeScript

Elija TypeScript en el editor y seleccione un perfil de sesión de desarrollo de Linux. Su imagen debe tener SJE, el motor que ejecuta el código del flujo de trabajo, en `/usr/local/bin/sje`. Use un solo módulo que comience con la exportación predeterminada de una función asíncrona. Antes solo puede haber comentarios, así que coloque los tipos y las funciones auxiliares después. El ejecutor proporciona las funciones directamente y elimina los tipos sin comprobarlos. No importe paquetes ni dependa de las variables globales de Node.js.

## Solicitar aprobación antes de ejecutar comandos

Guarde este flujo de trabajo e inícielo con `{"label":"test runner"}`. Rechace la solicitud de aprobación para probar la ruta de salida. Apruébela en una segunda ejecución para ver dos pasos en el mismo grupo.

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

Cada `command()` se ejecuta en una sesión desechable. Pase los resultados de forma explícita en lugar de esperar que el siguiente comando encuentre un archivo en el mismo disco. Para mantener un sandbox entre pasos y durante la reproducción, gestiónelo con `sand.provision` y las demás funciones auxiliares de `sand.*`.

## Referencia de funciones

- `command(name, argv)` devuelve `exitCode`, `stdout` y `stderr`. Pase el ejecutable en primer lugar.
- `agent(name, prompt)` devuelve `text` y un `sessionId` de SandCrew.
- `approval(name, prompt)` devuelve `true` o `false`. Gestione ambos resultados.
- `sleep(ms)` devuelve `null` una vez transcurrido el tiempo de espera. Especifique un intervalo de 0 a 365 días en milisegundos enteros.
- `waitForEvent(event)` devuelve el JSON que el propietario proporciona al paso en espera.
- `sand.devices()` enumera los dispositivos de OwnSand de la organización con su estado, límites, asignación, carga del host y estado de admisión.
- `sand.provision(spec)` crea un sandbox persistente de OwnSand y devuelve `sandboxId`, `deviceId`, `guestOs` y `restorePath`.
- `sand.exec(sandboxId, argv, execOptions)` ejecuta un comando en ese sandbox y devuelve `exitCode`, `stdout`, `stderr` y un indicador de truncamiento.
- `sand.readFile(sandboxId, path)` y `sand.writeFile(sandboxId, path, content, fileOptions)` leen y escriben archivos UTF-8 en ese sandbox.
- `sand.snapshot(sandboxId)`, `sand.pause(sandboxId)`, `sand.resume(sandboxId)` y `sand.release(sandboxId)` crean una instantánea, pausan o reanudan el sandbox, o lo liberan al terminar.
- `crew.run(spec)` inicia una sesión de SandCrew en un sandbox nuevo o existente y devuelve `sessionId`, `text`, `sandboxId` y `deviceId`.
- `crew.attach(sandboxId, spec)` conecta un agente de SandCrew a un sandbox existente y devuelve `sessionId`, `text`, `sandboxId` y `deviceId`.
- `crew.send(sessionId, prompt)` envía un turno de seguimiento a una sesión de SandCrew y devuelve `sessionId` y `text`.

Cada llamada acepta un objeto opcional de opciones de paso al final, después de sus argumentos específicos (como `execOptions`, `fileOptions` o `spec`). `group` etiqueta los pasos relacionados. `parent` es el número de una llamada anterior, contando a partir de 1. `retries` permite de 0 a 10 intentos adicionales, con un valor predeterminado de 0. Use los reintentos solo cuando sea seguro repetir el trabajo.

Use `await` para cada operación. Las llamadas realizadas a la vez forman un lote de hasta 128 operaciones. Cada ejecución admite 4096 operaciones. Los nombres de los pasos, los grupos y las etiquetas de eventos admiten hasta 256 bytes en UTF-8 cada uno. La carga útil de cada operación admite hasta 256 KiB de JSON. No supere los 30 segundos ni los 4 MiB de salida en cada invocación del script, incluidas las operaciones reproducidas.

Durante la [recuperación](/es/guide/sandflow/runs), SandFlow ejecuta el mismo código con los resultados guardados. Nunca use el reloj ni números aleatorios para elegir la siguiente llamada. Si la secuencia cambia, la ejecución se pausa.
