# Fluxos de trabalho em TypeScript

Escolha TypeScript no editor e selecione um perfil de sessão de desenvolvimento Linux. A imagem dele precisa ter o SJE, o mecanismo que executa o código do fluxo de trabalho, em `/usr/local/bin/sje`. Use um único módulo que comece com uma exportação padrão assíncrona. Antes dela só pode haver comentários, portanto coloque os tipos e as funções auxiliares depois. O executor fornece as funções diretamente e remove os tipos sem verificá-los. Não importe pacotes nem dependa de variáveis globais do Node.js.

## Solicitar aprovação antes de executar comandos

Salve este fluxo de trabalho e inicie-o com `{"label":"test runner"}`. Recuse a solicitação de aprovação para testar o encerramento antecipado. Aprove a solicitação na segunda execução para ver duas etapas no mesmo grupo.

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

Cada chamada a `command()` é executada em uma sessão descartável. Passe os resultados explicitamente em vez de esperar que o próximo comando encontre um arquivo no mesmo disco. Para manter um sandbox entre etapas e durante a reexecução, gerencie-o com `sand.provision` e as demais funções auxiliares de `sand.*`.

## Referência de funções

- `command(name, argv)` retorna `exitCode`, `stdout` e `stderr`. Passe o executável primeiro.
- `agent(name, prompt)` retorna `text` e um `sessionId` do SandCrew.
- `approval(name, prompt)` retorna `true` ou `false`. Trate os dois resultados.
- `sleep(ms)` retorna `null` após o intervalo de espera. Especifique um intervalo de 0 a 365 dias em milissegundos inteiros.
- `waitForEvent(event)` retorna o JSON que o proprietário fornece à etapa em espera.
- `sand.devices()` lista os dispositivos do OwnSand da organização com estado, limites, alocação, carga do host e status de admissão.
- `sand.provision(spec)` cria um sandbox persistente do OwnSand e retorna `sandboxId`, `deviceId`, `guestOs` e `restorePath`.
- `sand.exec(sandboxId, argv, execOptions)` executa um comando nesse sandbox e retorna `exitCode`, `stdout`, `stderr` e um indicador de truncamento.
- `sand.readFile(sandboxId, path)` e `sand.writeFile(sandboxId, path, content, fileOptions)` leem e gravam arquivos UTF-8 nesse sandbox.
- `sand.snapshot(sandboxId)`, `sand.pause(sandboxId)`, `sand.resume(sandboxId)` e `sand.release(sandboxId)` criam um snapshot, pausam ou retomam o sandbox, ou o liberam ao terminar.
- `crew.run(spec)` inicia uma sessão do SandCrew em um sandbox novo ou existente e retorna `sessionId`, `text`, `sandboxId` e `deviceId`.
- `crew.attach(sandboxId, spec)` conecta um agente do SandCrew a um sandbox existente e retorna `sessionId`, `text`, `sandboxId` e `deviceId`.
- `crew.send(sessionId, prompt)` envia um turno de acompanhamento a uma sessão do SandCrew e retorna `sessionId` e `text`.

Cada chamada aceita um objeto opcional de opções de etapa como último argumento, após os argumentos específicos da chamada (como `execOptions`, `fileOptions` ou `spec`). `group` atribui um rótulo a etapas relacionadas. `parent` é o número de uma chamada anterior, com a contagem a partir de 1. `retries` permite de 0 a 10 tentativas adicionais, com valor padrão de 0. Use novas tentativas somente quando for seguro repetir a operação.

Use `await` em todas as operações. As chamadas feitas em conjunto formam um lote de até 128 operações. Cada execução permite 4.096 operações. Os nomes das etapas, os grupos e os rótulos de eventos podem ter até 256 bytes em UTF-8 cada. A carga útil de cada operação pode conter até 256 KiB de JSON. Limite cada invocação do script a 30 segundos e 4 MiB de saída, incluindo as operações reexecutadas.

Durante a [recuperação](/pt-BR/guide/sandflow/runs), o SandFlow executa o mesmo código usando os resultados salvos. Nunca use o relógio nem números aleatórios para escolher a próxima chamada. Uma sequência diferente pausa a execução.
