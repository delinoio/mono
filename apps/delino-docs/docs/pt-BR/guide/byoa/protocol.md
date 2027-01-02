# Protocolo e transportes

`byoa serve --stdio` atende a um aplicativo pela entrada e saída padrão. Use o protocolo diretamente quando não usar o Tauri, por exemplo, no Electron, em uma extensão de editor ou em um programa escrito em outra linguagem.

A versão do protocolo é `1.1`. O `byoa` 0.2.6 e as versões anteriores usam `1.0`. O nome do pacote das mensagens é `delino.byoa.v1`. As [definições das mensagens](https://github.com/delinoio/mono/tree/byoa%400.3.2/protos/delino/byoa/v1) são arquivos do Protocol Buffers.

## Inicie o servidor

```sh
byoa serve --stdio --allow-dir /home/user/project
```

- `--allow-dir` permite execuções em um diretório e seus subdiretórios. O caminho deve ser absoluto, e o diretório deve existir. Repita a opção para adicionar outros diretórios. Sem ela, nenhuma execução pode ser iniciada.
- `--allow-auto-approve` permite execuções com aprovação automática.
- `--allow-codex-persistent-rules` oferece opções para aprovar permanentemente prefixos de comandos do Codex.
- `--agent-path <agent>=<path>` seleciona o executável de um agente.

Esses argumentos definem a política. Nenhuma mensagem pode alterá-los. Nunca permita que código não confiável os selecione.

O `byoa` grava apenas mensagens na saída padrão (stdout). Seu log é enviado para a saída de erro padrão (stderr), com um objeto JSON por linha. Leia ou descarte o conteúdo de stderr para que o buffer não fique cheio.

## Formato das mensagens

- Cada mensagem é um objeto JSON em UTF-8 em uma única linha que termina com um caractere de avanço de linha. Você grava uma `ClientMessage`, e o `byoa` grava uma `ServerMessage`.
- O JSON segue o formato JSON padrão do Protocol Buffers: nomes de campos em lower camel case, valores de enumeração com os nomes completos e horários como strings no formato RFC 3339.
- Campos com valor vazio ou igual a zero são omitidos. Os espaços no JSON podem variar, portanto, use um analisador de JSON.
- Cada linha tem no máximo 4 MiB. O `byoa` responde a linhas maiores com `ERROR_CODE_INVALID_REQUEST`.
- Ignore campos, valores de enumeração e mensagens que você não reconheça. Uma versão secundária posterior pode adicioná-los.

## Solicitações

Cada solicitação tem um `id` que você escolhe. Ele é exclusivo na conexão e tem no máximo 128 bytes. Cada resposta tem o mesmo valor em `requestId`. As solicitações podem ser executadas ao mesmo tempo, e suas respostas podem se intercalar.

Cada solicitação recebe exatamente uma mensagem final: a resposta ou `error`. Apenas `login` e `startRun` recebem mensagens de progresso antes da mensagem final.

| Solicitação        | Campos                                                                        | Progresso       | Mensagem final     |
| ------------------ | ----------------------------------------------------------------------------- | --------------- | ------------------ |
| `hello`            | `protocolVersion` (`major`, `minor`), `clientName`, `clientVersion`           | Nenhum          | `hello`            |
| `listAgents`       | Nenhum                                                                        | Nenhum          | `listAgents`       |
| `login`            | `agent`, `method`                                                             | `loginProgress` | `login`            |
| `logout`           | `agent`                                                                       | Nenhum          | `logout`           |
| `startRun`         | `agent`, `prompt`, `workingDirectory`, `permissionMode`, `sessionId`, `model` | `runEvent`      | `run`              |
| `answerPermission` | `runId`, `permissionRequestId`, `optionId`                                    | Nenhum          | `answerPermission` |
| `cancel`           | `targetId`                                                                    | Nenhum          | `cancel`           |

- `hello` deve ser a primeira solicitação. O `byoa` rejeita todas as solicitações que a antecedem.
- `runId` e `targetId` correspondem ao `id` da solicitação `startRun` ou `login`.
- Após um `cancel`, a solicitação de destino termina com `ERROR_CODE_CANCELLED`, a menos que já tenha terminado.
- `requestId` só é omitido em um erro quando o `byoa` não consegue usar o ID da linha enviada.

## Exemplo

Estas linhas iniciam uma execução e permitem um comando. `>` indica uma linha que você grava, e `<` indica uma linha do `byoa`:

```text
> {"id":"1","hello":{"protocolVersion":{"major":1,"minor":0},"clientName":"my-app"}}
< {"requestId":"1","hello":{"protocolVersion":{"major":1,"minor":1},"byoaVersion":"0.3.2"}}
> {"id":"2","startRun":{"agent":"AGENT_CLAUDE_CODE","prompt":"Run the tests","workingDirectory":"/home/user/project","permissionMode":"PERMISSION_MODE_ASK"}}
< {"requestId":"2","runEvent":{"sequence":1,"time":"2026-12-25T03:34:19.862807Z","started":{"sessionId":"3f0c2b1e-7a55-4c1d-9b52-0d5f7f6d9a10","model":"claude-sonnet"}}}
< {"requestId":"2","runEvent":{"sequence":2,"time":"2026-12-25T03:34:19.863Z","messageChunk":{"textId":"m1#0","text":"I will run the tests."}}}
< {"requestId":"2","runEvent":{"sequence":3,"time":"2026-12-25T03:34:19.863060Z","permissionRequest":{"permissionRequestId":"1","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_PENDING","command":"npm test"},"options":[{"optionId":"allow","label":"Allow once","kind":"PERMISSION_OPTION_KIND_ALLOW_ONCE"},{"optionId":"reject","label":"Reject","kind":"PERMISSION_OPTION_KIND_REJECT_ONCE"}]}}}
> {"id":"3","answerPermission":{"runId":"2","permissionRequestId":"1","optionId":"allow"}}
< {"requestId":"2","runEvent":{"sequence":4,"time":"2026-12-25T03:34:21.759840Z","permissionResolved":{"permissionRequestId":"1","optionId":"allow"}}}
< {"requestId":"3","answerPermission":{}}
< {"requestId":"2","runEvent":{"sequence":5,"time":"2026-12-25T03:34:21.762122Z","toolCall":{"toolCallId":"t1","title":"npm test","kind":"TOOL_KIND_EXECUTE","status":"TOOL_CALL_STATUS_COMPLETED","command":"npm test","output":"3 tests passed"}}}
< {"requestId":"2","run":{"outcome":"RUN_OUTCOME_COMPLETED"}}
```

## Estado dos agentes {#agent-status}

`listAgents` retorna uma entrada em `agents` para cada agente compatível, mesmo quando ele não está instalado:

| Campo            | Valores                                                                                                          |
| ---------------- | ---------------------------------------------------------------------------------------------------------------- |
| `agent`          | `AGENT_CODEX`, `AGENT_CLAUDE_CODE`, `AGENT_GROK`, `AGENT_ANTIGRAVITY`, `AGENT_OPENCODE`                          |
| `installState`   | `INSTALL_STATE_NOT_INSTALLED`, `INSTALL_STATE_INCOMPATIBLE`, `INSTALL_STATE_INSTALLED`                           |
| `version`        | A versão instalada. Omitido quando a versão é desconhecida.                                                      |
| `minimumVersion` | A versão mais antiga compatível com o `byoa`.                                                                    |
| `loginState`     | `LOGIN_STATE_LOGGED_OUT`, `LOGIN_STATE_LOGGED_IN`, `LOGIN_STATE_UNKNOWN`                                         |
| `account`        | `kind` (`ACCOUNT_KIND_SUBSCRIPTION`, `ACCOUNT_KIND_API_KEY` ou `ACCOUNT_KIND_OTHER`), `displayName` e `planName` |
| `loginMethods`   | `LOGIN_METHOD_BROWSER`, `LOGIN_METHOD_DEVICE_CODE`. Omitido quando o usuário entra pelo próprio agente.          |
| `capabilities`   | `AGENT_CAPABILITY_PERMISSION_REQUESTS`, `AGENT_CAPABILITY_RESUME_SESSION`, `AGENT_CAPABILITY_LOGOUT`             |

Um agente está pronto quando está instalado e o login foi feito. O `byoa` não envia nenhuma mensagem quando um estado muda. Consulte novamente após uma ação do usuário.

Uma mensagem `loginProgress` contém uma das etapas a seguir. Cada nova etapa substitui a anterior:

- `browser` com `url` e `openedByAgent`. Abra a página, a menos que o agente já a tenha aberto.
- `deviceCode` com `verificationUrl`, `userCode` e, quando informado pelo agente, `expireTime`.

## Eventos de execução

Cada `runEvent` tem um número de sequência (`sequence`), que começa em 1 e não tem lacunas, um horário (`time`) e um dos seguintes eventos:

| Evento               | Conteúdo                                                                                                    |
| -------------------- | ----------------------------------------------------------------------------------------------------------- |
| `started`            | `sessionId` e `model`. O primeiro evento de uma execução que chegou ao agente.                              |
| `messageChunk`       | `textId` e `text`. Concatene as partes com o mesmo `textId`.                                                |
| `reasoningChunk`     | `textId` e `text` do raciocínio.                                                                            |
| `toolCall`           | O estado atual completo de uma chamada de ferramenta. Substitui o estado anterior com o mesmo `toolCallId`. |
| `permissionRequest`  | `permissionRequestId`, `toolCall`, `reason` e `options`. Envie `answerPermission` com um `optionId`.        |
| `permissionResolved` | A solicitação foi encerrada. `optionId` é omitido quando ela é encerrada sem resposta.                      |

Uma `toolCall` contém `toolCallId`, `title`, `kind`, `status`, `command`, `paths`, `diffs` (`path` e `unifiedDiff`), `output` e `truncated`.

A partir do protocolo `1.1`, uma `toolCall` do tipo `TOOL_KIND_EXECUTE` também pode ter `workingDirectory` e `workingDirectoryOutsideRun`. Os drivers do Grok Build, do Antigravity CLI e do OpenCode os definem quando o agente informa um local. `workingDirectoryOutsideRun` é `true` quando o diretório está fora do diretório da execução ou o `byoa` não consegue resolvê-lo.

- `kind`: `TOOL_KIND_READ`, `TOOL_KIND_EDIT`, `TOOL_KIND_SEARCH`, `TOOL_KIND_EXECUTE`, `TOOL_KIND_FETCH` ou `TOOL_KIND_OTHER`
- `status`: `TOOL_CALL_STATUS_PENDING`, `TOOL_CALL_STATUS_IN_PROGRESS`, `TOOL_CALL_STATUS_COMPLETED` ou `TOOL_CALL_STATUS_FAILED`

`permissionMode` deve ser `PERMISSION_MODE_ASK` ou `PERMISSION_MODE_AUTO_APPROVE`. Não há valor padrão.

O `outcome` da mensagem final `run` é `RUN_OUTCOME_COMPLETED`, `RUN_OUTCOME_REFUSED`, `RUN_OUTCOME_LIMIT_REACHED` ou `RUN_OUTCOME_REJECTED`. Uma execução que falha ou é cancelada termina com `error`. Essa mensagem contém um `code`, uma `message` para desenvolvedores e, quando informado pelo agente, um `retryTime`. Consulte [todos os códigos de erro](/pt-BR/guide/byoa/troubleshooting#error-codes).

## Processos dos agentes

- Codex, Grok, Antigravity e OpenCode têm, cada um, um único processo para todas as sessões de uma conexão. O OpenCode tem um segundo processo para aprovação automática. O Claude Code tem um processo para cada execução.
- O `byoa` encerra processos que ficam sem trabalho por 5 minutos. A próxima execução inicia o processo novamente.
- Quando um processo termina inesperadamente, as demais execuções e operações de login ativas desse processo terminam com `ERROR_CODE_AGENT_FAILED`.
- `listAgents` reinicia um processo de agente ocioso para que ele detecte um login ou logout feito em outro programa.

## Encerre a conexão

Feche a entrada padrão (stdin). Em seguida, o `byoa` cancela as execuções e as operações de login, encerra os agentes e sai em no máximo 25 segundos. Isso também acontece quando seu aplicativo falha inesperadamente.

Continue lendo stdout enquanto a conexão estiver aberta. Se você não ler a saída e também enviar muitas solicitações, o `byoa` será encerrado após 30 segundos.

## Implemente um transporte

`@delino/byoa-react` funciona com qualquer objeto que implemente `Transport`. Um transporte abre uma conexão, envia as mensagens na ordem e informa o encerramento:

```ts
interface Transport {
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}
interface TransportHandlers {
  onMessage(message: ServerMessage): void;
  onClose(reason: TransportCloseReason): void;
}
interface TransportConnection {
  send(message: ClientMessage): Promise<void>;
  close(): Promise<void>;
}
```

- Quando não for possível abrir a conexão, rejeite `connect` com um `TransportError` e não chame nenhum manipulador.
- Chame `onClose` exatamente uma vez para cada conexão aberta. Não entregue nenhuma mensagem depois disso.
- Rejeite `send` quando a conexão estiver fechada.

| `TransportCloseReason` | Use quando                                       | `AgentSetup` exibe        |
| ---------------------- | ------------------------------------------------ | ------------------------- |
| `CommandNotFound`      | O executável do `byoa` não foi encontrado.       | **BYOA is not installed** |
| `StartFailed`          | O `byoa` não foi iniciado.                       | **BYOA stopped**          |
| `UnexpectedExit`       | A conexão terminou sem que você a tenha fechado. | **BYOA stopped**          |
| `Closed`               | Seu código chamou `close`.                       | Nada                      |

### Exemplo para Node.js

Instale os pacotes. A versão de `@bufbuild/protobuf` deve ser a mesma usada nos pacotes do BYOA:

```sh
npm install --save-exact @delino/byoa-protocol@0.1.7 @bufbuild/protobuf@2.16.0
```

Este arquivo, `transport.ts`, inicia o `byoa` como um processo filho:

```ts
import { spawn } from "node:child_process";
import { fromJsonString, toJsonString } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  TransportError,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";

export function createStdioTransport(
  command: string,
  allowedDirectories: string[],
): Transport {
  return {
    async connect(handlers) {
      const child = spawn(
        command,
        [
          "serve",
          "--stdio",
          ...allowedDirectories.flatMap((path) => ["--allow-dir", path]),
        ],
        { stdio: ["pipe", "pipe", "ignore"] },
      );
      await new Promise<void>((resolve, reject) => {
        child.once("spawn", resolve);
        child.once("error", (cause: NodeJS.ErrnoException) => {
          const reason =
            cause.code === "ENOENT"
              ? TransportCloseReason.CommandNotFound
              : TransportCloseReason.StartFailed;
          reject(new TransportError(reason, { cause }));
        });
      });

      let closed = false;
      const finish = (reason: TransportCloseReason) => {
        if (closed) return;
        closed = true;
        handlers.onClose(reason);
      };
      let rest = "";
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (text: string) => {
        const lines = (rest + text).split("\n");
        rest = lines.pop() ?? "";
        for (const line of lines) {
          if (closed) return;
          handlers.onMessage(
            fromJsonString(ServerMessageSchema, line, {
              ignoreUnknownFields: true,
            }),
          );
        }
      });
      // A write to an ended process fails. The event "close" reports the end.
      child.stdin.on("error", () => {});
      child.once("close", () => finish(TransportCloseReason.UnexpectedExit));

      return {
        async send(message) {
          if (closed) throw new TransportError(TransportCloseReason.Closed);
          child.stdin.write(`${toJsonString(ClientMessageSchema, message)}\n`);
        },
        async close() {
          finish(TransportCloseReason.Closed);
          child.stdin.end();
        },
      };
    },
  };
}
```

Este programa usa o transporte sem o React. Ele imprime a resposta do Codex e rejeita todas as solicitações de permissão:

```ts
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Agent } from "@delino/byoa-protocol/v1/agent_pb";
import {
  PermissionMode,
  PermissionOptionKind,
} from "@delino/byoa-protocol/v1/run_pb";
import { ClientMessageSchema, ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { createStdioTransport } from "./transport.ts";

type Request = MessageInitShape<typeof ClientMessageSchema>["request"];

const directory = process.cwd();
let next = 1;
const send = (request: Request) =>
  connection.send(create(ClientMessageSchema, { id: String(next++), request }));

const connection = await createStdioTransport("byoa", [directory]).connect({
  onClose: (reason) => console.error(`connection: ${reason}`),
  onMessage: ({ requestId, message }) => {
    if (message.case === "error") {
      console.error(ErrorCode[message.value.code], message.value.message);
      void connection.close();
    } else if (message.case === "run") {
      void connection.close();
    } else if (message.case === "runEvent") {
      const { event } = message.value;
      if (event.case === "messageChunk") {
        process.stdout.write(event.value.text);
      } else if (event.case === "permissionRequest") {
        const option = event.value.options.find(
          ({ kind }) => kind === PermissionOptionKind.REJECT_ONCE,
        );
        void send({
          case: "answerPermission",
          value: {
            runId: requestId,
            permissionRequestId: event.value.permissionRequestId,
            optionId: option?.optionId,
          },
        });
      }
    }
  },
});

await send({
  case: "hello",
  value: { protocolVersion: { major: 1, minor: 0 }, clientName: "example" },
});
await send({
  case: "startRun",
  value: {
    agent: Agent.CODEX,
    prompt: "Explain this repository",
    workingDirectory: directory,
    permissionMode: PermissionMode.ASK,
  },
});
```

Salve o programa como `run.ts` e execute-o com `node run.ts` no Node.js 24 ou posterior.

Em um aplicativo com interface web, como o Electron, mantenha esse código no processo principal. O conteúdo web não deve selecionar o comando nem os diretórios.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/byoa/security) descreve o limite entre seu código e o conteúdo web.
- [Solução de problemas](/pt-BR/guide/byoa/troubleshooting) lista os códigos de erro.
