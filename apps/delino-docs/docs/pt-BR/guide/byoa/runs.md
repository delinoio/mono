# Execuções e permissões

Uma execução corresponde a um turno de um agente: um prompt, os eventos do agente e um resultado. Esta página descreve como as execuções se comportam em um aplicativo, no terminal e no protocolo.

## Iniciar uma execução

Uma execução precisa de um agente, um prompt e um diretório de trabalho. No React, use [`useRun`](/pt-BR/guide/byoa/react-hooks#use-run). No terminal, use [`byoa run`](/pt-BR/guide/byoa/command-line#run-a-prompt).

- O agente deve estar instalado, ter uma versão suficientemente recente e estar autenticado.
- Em um aplicativo, o diretório de trabalho deve ser um caminho absoluto dentro de um diretório permitido pela [política](/pt-BR/guide/byoa/tauri#set-the-policy). O `byoa` resolve os links simbólicos antes de comparar os caminhos. A permissão de um diretório não se estende ao destino de um link que está nele. No Windows, o `byoa` 0.3.0 e versões posteriores também resolvem junções.
- O prompt não pode estar vazio.
- O modelo é opcional. Se você não especificar um modelo, o agente usará o modelo padrão. Os nomes dos modelos são fornecidos pelo agente. Um nome desconhecido gera o erro `INVALID_REQUEST`.

Um agente pode trabalhar em várias execuções ao mesmo tempo, por exemplo, em duas janelas ou em duas sessões.

## Solicitações de permissão

Uma execução tem um de dois modos:

- **Perguntar** é o padrão. O agente pede permissão antes de realizar uma ação que a exige e aguarda a resposta.
- **Aprovação automática** permite que o agente aja sem fazer perguntas.

Uma solicitação de permissão tem os seguintes elementos:

| Elemento              | Significado                                                                                                                       |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Chamada de ferramenta | O tipo de ação, o título, o comando, os caminhos e as alterações. Em um comando, ela também pode incluir o diretório de trabalho. |
| Motivo                | O motivo apresentado pelo agente. Pode estar vazio.                                                                               |
| Opções                | As respostas possíveis. Cada opção tem um ID, um rótulo e um tipo.                                                                |

O agente decide quais opções cada solicitação oferece. Os tipos são:

| Tipo            | Efeito                                                                                                                                                                                                                     |
| --------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ALLOW_ONCE`    | Permite apenas esta ação.                                                                                                                                                                                                  |
| `ALLOW_ALWAYS`  | Permite esta ação e outras semelhantes no futuro. O rótulo descreve o alcance da permissão. O agente decide por quanto tempo ela é válida e pode armazenar a regra. No Claude Code, ela vale apenas para a execução atual. |
| `REJECT_ONCE`   | Rejeita esta ação. O agente pode continuar de outra forma ou encerrar o turno.                                                                                                                                             |
| `REJECT_ALWAYS` | Rejeita esta ação e outras semelhantes no futuro.                                                                                                                                                                          |

Ao criar sua própria interface:

- Mostre o comando ou o título, todos os caminhos, as alterações e o motivo. O usuário toma a decisão com base nessas informações.
- Nas chamadas de execução, mostre o diretório de trabalho informado e avise se ele estiver fora do diretório da execução. Remova os caracteres de controle e os que alteram a direção do texto antes de exibir o caminho.
- Quando `truncated` for verdadeiro, informe ao usuário que a ação é mais longa que o trecho exibido.
- Exiba o texto como texto simples, nunca como HTML.
- Não selecione uma opção pelo usuário nem mova o foco para **Permitir** quando uma solicitação aparecer.
- Remova a solicitação quando ela for encerrada. O agente pode retirá-la, e o cancelamento da execução também a encerra. `RunView` e `useRun` fazem isso por você.

Não há prazo para responder. Uma solicitação sem resposta fica pendente até o fim da execução.

As solicitações de permissão não oferecem proteção completa. [Cada agente realiza algumas ações sem solicitar permissão](/pt-BR/guide/byoa/agents#permissions).

O BYOA oferece opções para aprovar permanentemente prefixos de comandos do Codex apenas quando o aplicativo host as habilita. Uma regra permanente se aplica a todas as sessões e a todos os projetos do Codex, inclusive a comandos com argumentos adicionais. O Codex salva a regra quando o usuário seleciona a opção. O rótulo mostra o prefixo completo do comando. O BYOA omite a opção se o rótulo exceder 1024 bytes. As aprovações válidas apenas na sessão ainda podem aparecer, e as regras existentes do Codex continuam a valer.

## Aprovação automática {#automatic-approval}

Em um aplicativo, as duas partes precisam permitir a aprovação automática:

1. O código Rust chama `allow_auto_approve()` na política.
2. O conteúdo web define `autoApprove: true` para a execução.

```tsx
import { type AgentId, useRun } from "@delino/byoa-react";

export function AutomaticRun({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  const start = () =>
    run.start({
      agent,
      prompt: "Update the dependencies and run the tests",
      workingDirectory: directory,
      autoApprove: true,
    });
  return (
    <button type="button" onClick={start}>
      Run without questions
    </button>
  );
}
```

Sem a primeira parte, a execução falha com `AUTO_APPROVE_NOT_ALLOWED`. No terminal, use `byoa run --auto-approve`.

O modo vale para uma única execução. Uma execução posterior na mesma sessão volta a pedir permissão, a menos que você defina o modo novamente.

**Aviso:** Um agente com aprovação automática pode executar qualquer comando, alterar qualquer arquivo e usar a rede com as permissões do usuário. Nesse modo, o Codex também funciona sem o sandbox. Ofereça esse modo somente se o usuário entender essas implicações.

## Cancelar uma execução

Chame `cancel()` de `useRun`, selecione **Stop** em `RunView` ou pressione Ctrl+C no terminal.

- O `byoa` instrui o agente a interromper o turno. Se o agente não parar em 10 segundos, o `byoa` encerra o processo do agente. As outras execuções ativas do mesmo agente nessa conexão falham com `AGENT_FAILED`, pois compartilham o processo. O Claude Code tem um processo para cada execução, por isso as outras execuções continuam.
- Todas as solicitações de permissão em aberto da execução são encerradas.
- As alterações que o agente já fez permanecem nos arquivos.
- Você pode continuar a sessão com uma nova execução.

A execução também é cancelada quando o componente que usa `useRun` é desmontado, quando a janela é fechada ou carrega outra página e quando o aplicativo é encerrado.

## Continuar uma sessão

Cada execução informa um ID de sessão quando o agente inicia. Para continuar a conversa, inicie uma nova execução com esse ID.

- Use o mesmo agente. Uma sessão pertence a um único agente.
- Use o mesmo diretório de trabalho. O Claude Code só encontra uma sessão no diretório em que ela foi iniciada.
- Defina o modelo novamente se não quiser usar o modelo padrão. Uma execução não reutiliza o modelo nem o modo de permissão da execução anterior.
- Uma sessão só pode ter uma execução ativa por vez. Uma segunda execução falha com `INVALID_REQUEST`.

O agente armazena a sessão. O BYOA não armazena nada, por isso seu aplicativo precisa guardar os IDs das sessões. Você também pode continuar uma sessão depois de reiniciar o aplicativo. Quando o agente não encontra a sessão, a execução falha com `NOT_FOUND`. Nesse caso, inicie uma nova sessão.

## Resultados

| Resultado       | Significado                                                                                            | Código de saída de `byoa run` |
| --------------- | ------------------------------------------------------------------------------------------------------ | ----------------------------- |
| Concluída       | O agente terminou o turno. Isso não significa que a tarefa foi bem-sucedida.                           | 0                             |
| Recusada        | O modelo recusou a solicitação.                                                                        | 1                             |
| Limite atingido | O agente parou ao atingir seu próprio limite de tokens ou etapas. Envie outra mensagem para continuar. | 1                             |
| Rejeitada       | O agente encerrou o turno porque o usuário rejeitou uma ação.                                          | 1                             |
| Cancelada       | O usuário interrompeu a execução.                                                                      | 130                           |
| Falha           | A execução tem um [código de erro](/pt-BR/guide/byoa/troubleshooting#error-codes).                     | 1                             |

O limite de uso de um plano não corresponde ao resultado "Limite atingido". Ele gera o erro `USAGE_LIMIT_REACHED`, que apenas o Codex e o Claude Code informam.

O BYOA nunca repete uma execução que falhou, pois o agente já pode ter alterado arquivos. Deixe o usuário decidir.

## Limites de tamanho

- O `byoa` trunca a saída e as alterações de uma chamada de ferramenta quando a chamada ultrapassa 3 MiB. Nesse caso, o campo `truncated` é verdadeiro.
- O prompt e a respectiva solicitação devem caber em uma única mensagem de 4 MiB.
- O ID de sessão tem no máximo 1024 caracteres, e o nome do modelo, 256. Eles contêm apenas letras, dígitos e `. _ : / @ + [ ] -` e começam com uma letra ou um dígito.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/byoa/security) descreve o que um agente pode acessar.
- [Protocolo e transportes](/pt-BR/guide/byoa/protocol) descreve as mensagens de uma execução.
