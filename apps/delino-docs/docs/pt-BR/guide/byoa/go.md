# Pacotes Go

Um programa em Go pode executar os agentes diretamente, sem o comando `byoa`. Os pacotes estão no módulo `github.com/delinoio/mono`.

| Pacote                                           | Conteúdo                                                                    |
| ------------------------------------------------ | --------------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | A interface `Driver`, o tipo `Execution` para uma execução e o tipo de erro |
| `github.com/delinoio/mono/go/byoa/codex`         | O driver do Codex                                                           |
| `github.com/delinoio/mono/go/byoa/claude`        | O driver do Claude Code                                                     |
| `github.com/delinoio/mono/go/byoa/acp`           | Os drivers do Grok Build, do Antigravity CLI e do OpenCode                  |
| `github.com/delinoio/mono/go/byoa/serve`         | O servidor do protocolo e sua política                                      |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | As mensagens, com o nome de pacote `byoav1`                                 |

## Instalação

O módulo não tem uma tag de versão que o Go possa usar. Use o commit de uma versão lançada. Este é o commit de `byoa@0.3.1`:

```sh
go get github.com/delinoio/mono/go/byoa/claude@5a2de01c982eb4f2d8c6cbc979834ef1732f72e8
```

Você precisa do Go 1.26.1 ou posterior. Os pacotes podem mudar sem aviso prévio em um commit posterior, por isso, consulte as alterações antes de atualizar.

## Executar um agente

Este programa executa um prompt com o Claude Code no diretório atual, exibe a resposta e rejeita cada solicitação de permissão:

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/claude"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, agent.ProtoError(err).GetCode(), err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	directory, err := os.Getwd()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	driver := claude.New("", log)
	defer driver.Close()

	var execution *agent.Execution
	execution = agent.NewExecution(driver, agent.RunRequest{
		Prompt:    "Explain this repository",
		Directory: directory,
	}, func(event *byoav1.RunEvent) {
		if chunk := event.GetMessageChunk(); chunk != nil {
			fmt.Print(chunk.GetText())
		}
		if request := event.GetPermissionRequest(); request != nil {
			go reject(execution, request)
		}
	})
	outcome, err := execution.Run(ctx)
	if err != nil {
		return err
	}
	fmt.Println("\n" + outcome.String())
	return nil
}

func reject(execution *agent.Execution, request *byoav1.PermissionRequest) {
	for _, option := range request.GetOptions() {
		if option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
			_ = execution.Answer(request.GetPermissionRequestId(), option.GetOptionId())
			return
		}
	}
}
```

- O primeiro argumento de `claude.New` é o caminho absoluto do executável. Quando está vazio, o driver [procura o programa](/pt-BR/guide/byoa/agents#search).
- Os outros drivers são `codex.New`, `acp.NewGrok`, `acp.NewAntigravity` e `acp.NewOpenCode`. Eles têm os mesmos argumentos.
- A função de tratamento de eventos recebe um evento por vez, em ordem. Ela não deve chamar métodos de `Execution`, por isso o exemplo responde em outra goroutine.
- Cancele o contexto para interromper a execução. Nesse caso, `Run` retorna `context.Canceled`.
- Chame `Close` no driver quando não precisar mais dele. Isso encerra os processos do agente.

## RunRequest

| Campo                       | Significado                                                                                                   |
| --------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `Prompt`                    | O prompt.                                                                                                     |
| `Directory`                 | Um caminho absoluto sem links simbólicos. Use `filepath.EvalSymlinks` para um caminho fornecido pelo usuário. |
| `AutoApprove`               | O agente age sem fazer perguntas.                                                                             |
| `AllowCodexPersistentRules` | Oferece opções para aprovar permanentemente prefixos de comandos do Codex. O valor padrão é `false`.          |
| `SessionID`                 | Continua uma sessão. Se estiver vazio, inicia uma nova sessão.                                                |
| `Model`                     | O modelo do agente. Se estiver vazio, seleciona o modelo padrão.                                              |

**Aviso:** Os drivers não verificam nenhuma política. Seu programa deve decidir quais diretórios permite. Quando um ID de sessão ou um modelo vier de uma fonte externa, valide o ID de sessão com `agent.ValidSessionID` e o modelo com `agent.ValidIdentifier`, pois eles serão usados como argumentos do agente.

## Status e login

- `driver.Status(ctx)` retorna o [status do agente](/pt-BR/guide/byoa/protocol#agent-status).
- `driver.Login(ctx, method, progress)` inicia o login do agente e aguarda sua conclusão. A função `progress` recebe a página ou o código que você deve mostrar ao usuário. Os drivers do Claude Code e do OpenCode retornam um erro porque o usuário entra pelo próprio agente.
- `driver.Logout(ctx)` encerra a sessão do agente em todos os programas.

## Erros

Um erro de driver é do tipo `*agent.Error` e contém os campos `Code`, `Message` e `RetryTime`. `agent.ProtoError(err)` converte cada erro no tipo de mensagem de erro do protocolo e oculta o texto de erros desconhecidos. Consulte [todos os códigos de erro](/pt-BR/guide/byoa/troubleshooting#error-codes).

## Próximas etapas

- [Execuções e permissões](/pt-BR/guide/byoa/runs) descreve o comportamento de uma execução.
- [Protocolo e transportes](/pt-BR/guide/byoa/protocol) descreve os eventos.
