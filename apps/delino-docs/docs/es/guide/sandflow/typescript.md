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

Cada comando se ejecuta en una sesión desechable. Pase los resultados de forma explícita en lugar de esperar que el siguiente comando encuentre un archivo en el mismo disco.

## Referencia de funciones

- `command(name, argv)` devuelve `exitCode`, `stdout` y `stderr`. Pase el ejecutable en primer lugar.
- `agent(name, prompt)` devuelve `text` y un `sessionId` de SandCrew.
- `approval(name, prompt)` devuelve `true` o `false`. Gestione ambos resultados.
- `sleep(ms)` devuelve `null` una vez transcurrido el tiempo de espera. Especifique un intervalo de 0 a 365 días en milisegundos enteros.
- `waitForEvent(event)` devuelve el JSON que el propietario proporciona al paso en espera.

Todas las llamadas aceptan un objeto de opciones como último argumento. `group` etiqueta los pasos relacionados. `parent` es el número de una llamada anterior, contando a partir de 1. `retries` permite de 0 a 10 intentos adicionales, con un valor predeterminado de 0. Use los reintentos solo cuando sea seguro repetir el trabajo.

Use `await` para cada operación. Las llamadas realizadas a la vez forman un lote de hasta 128 operaciones. Cada ejecución admite 1024 operaciones. Los nombres de los pasos, los grupos y las etiquetas de eventos admiten hasta 256 bytes en UTF-8 cada uno. La carga útil de cada operación admite hasta 256 KiB de JSON. No supere los 30 segundos ni los 4 MiB de salida en cada invocación del script, incluidas las operaciones reproducidas.

Durante la [recuperación](/es/guide/sandflow/runs), SandFlow ejecuta el mismo código con los resultados guardados. Nunca use el reloj ni números aleatorios para elegir la siguiente llamada. Si la secuencia cambia, la ejecución se pausa.
