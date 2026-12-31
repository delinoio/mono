# SDK para Go

O pacote `github.com/delinoio/mono/go/sandrun` para Go permite usar [sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions) em um programa Go. Ele oferece as mesmas funções da CLI: criar uma sessão, aguardar, copiar arquivos, executar comandos e baixar resultados.

Não há um pacote npm para o SandRun nesta versão.

## Instalação

Você precisa do Go 1.26.1 ou posterior.

```sh
go get github.com/delinoio/mono/go/sandrun
```

O pacote não tem tags de versão. O comando `go get` seleciona o commit mais recente e registra a versão exata dele no seu `go.mod`, por exemplo, `v0.0.0-20261225032732-2846e2f89c48`. A compilação não muda até que você execute `go get` novamente. Um commit mais recente pode conter alterações incompatíveis, por isso, teste seu programa após uma atualização.

A função `Sync` também requer o `git` no computador que executa o programa.

## Credenciais

Defina `APIKey` com uma [chave de API pessoal](/pt-BR/guide/sandrun/organization). A chave funciona para sessões de desenvolvimento em uma única organização. Os outros serviços do cliente, como o de perfis de executor, rejeitam a chave com o erro `permission_denied`.

## Exemplo

Este programa cria uma sessão com o perfil `linux-dev`, copia o diretório atual, executa os testes e baixa o diretório `dist`. Ele lê a chave e o ID da organização das variáveis de ambiente.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	org := os.Getenv("SANDRUN_ORG")
	client, err := sandrun.New(sandrun.Options{APIKey: os.Getenv("SANDRUN_API_KEY")})
	if err != nil {
		return err
	}

	profileID := ""
	for p, err := range client.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}) {
		if err != nil {
			return err
		}
		if p.GetName() == "linux-dev" {
			profileID = p.GetRunnerProfileId()
		}
	}
	if profileID == "" {
		return fmt.Errorf("no dev session profile has the name linux-dev")
	}

	created, err := client.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId:  org,
		RunnerProfileId: profileID,
		Label:           "go-sdk",
	}))
	if err != nil {
		return err
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	defer client.DevSessions().DeleteDevSession(context.WithoutCancel(ctx), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: org,
		DevSessionId:   id,
	}))

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	session, err := client.WaitDevSession(waitCtx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil {
		return err
	}
	if session.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return fmt.Errorf("the session ended: %s", session.GetEndReason())
	}

	if _, err := client.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: id, LocalDir: "."}); err != nil {
		return err
	}

	result, err := client.Exec(ctx, sandrun.ExecParams{
		OrganizationID: org,
		DevSessionID:   id,
		Command:        []string{"make", "test"},
		OnEvent: func(event sandrun.ExecEvent) error {
			switch event.Kind {
			case sandrun.ExecEventStdout:
				_, err := os.Stdout.Write(event.Data)
				return err
			case sandrun.ExecEventStderr:
				_, err := os.Stderr.Write(event.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the tests did not pass: %s", result.Kind)
	}

	_, err = client.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: id, GuestPath: "dist", LocalPath: "dist-linux"})
	return err
}
```

Execute `go mod tidy` após adicionar as importações.

## Funções

| Função                                                  | Uso                                                                                                                                                                  |
| ------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | Cria um cliente. Defina `APIKey`. O campo `Logger` aceita um logger do `slog` para mensagens de depuração.                                                           |
| `client.DevSessions()`                                  | Retorna o cliente gerado com todas as chamadas para sessões de desenvolvimento, como `CreateDevSession` e `DeleteDevSession`                                         |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | Percorrem todas as páginas de uma lista                                                                                                                              |
| `client.WaitDevSession`                                 | Aguarda até que a sessão esteja em execução ou seja encerrada. Consulta o estado a cada 2 segundos, a menos que você defina `Interval`. Defina um prazo no contexto. |
| `client.Sync`                                           | Copia uma árvore de trabalho do Git para o espaço de trabalho                                                                                                        |
| `client.Exec`                                           | Executa um comando, envia a saída para `OnEvent` e retorna o resultado                                                                                               |
| `client.AttachExec`                                     | Retoma a leitura da saída de um comando a partir das posições especificadas                                                                                          |
| `client.Download`                                       | Copia um arquivo ou diretório para um caminho local, substituindo o conteúdo desse caminho                                                                           |

A [documentação do pacote](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun) lista todos os tipos e campos.

## Resultados e erros

- `Exec` retorna um erro apenas quando não consegue obter o resultado. A falha de um comando não gera um erro, por isso verifique os campos `Kind` e `ExitCode` do resultado.
- `ExecResult.Incomplete` é verdadeiro quando parte da saída foi perdida.
- Se a conexão for interrompida, `Exec` se reconecta e retoma a leitura na posição correta. Se não conseguir continuar, retorna um `*sandrun.ExecStreamError` com o `ExecID` e as posições para `AttachExec`. O comando ainda pode estar em execução na sessão.
- Os erros do servidor têm um código. Use `connect.CodeOf(err)` para consultá-lo. Por exemplo, o código de uma sessão que não está em execução é `connect.CodeFailedPrecondition`.
- `sandrun.ErrSyncLocked` e `sandrun.ErrNotGitWorkTree` identificam erros comuns de `Sync`. O tipo `*sandrun.LimitError` lista os arquivos grandes demais.
- Para repetir `CreateDevSession` depois de um resultado incerto, defina `ClientRequestId` com um UUID v7 já na primeira chamada e reutilize-o com o mesmo perfil e rótulo. A nova tentativa retorna a primeira sessão em vez de criar outra.

Quando o contexto termina, `Exec` interrompe a leitura, mas o comando continua em execução na sessão. Para interromper o comando, defina `Timeout` ou exclua a sessão.

## Próximos passos

- [Sessões de desenvolvimento](/pt-BR/guide/sandrun/dev-sessions) explica as regras e os limites para arquivos e comandos.
