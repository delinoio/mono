# SDK para Go

Com o SDK para Go, um programa em Go pode fazer o mesmo que a CLI: criar sandboxes, executar comandos, copiar arquivos e consultar dispositivos e snapshots. O SDK usa a Licença Apache 2.0.

Há um SDK para TypeScript no repositório de código-fonte, mas ele não está publicado no npm nesta versão.

## Instalação {#install}

Você precisa do Go 1.26.1 ou posterior.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

O SDK não tem tags de versão. O comando `go get` seleciona o commit mais recente do repositório e o registra em `go.mod` como uma versão no formato `v0.0.0-<date>-<commit>`. As compilações posteriores usam o mesmo commit. Execute `go get` novamente para atualizar o SDK e teste seu programa após cada atualização. O SDK não garante uma interface estável entre commits.

## Criar um cliente {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

Sem opções, o cliente lê a chave de API de `OWNSAND_API_KEY` e o ID da organização de `OWNSAND_ORG`. `New` retorna `ownsand.ErrNoCredential` sem uma credencial, enquanto chamadas que exigem uma organização retornam `ownsand.ErrNoOrganization`.

| Opção            | Padrão                          | Significado                                                                |
| ---------------- | ------------------------------- | -------------------------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | Chave de API da organização ou pessoal                                     |
| `OrganizationID` | `OWNSAND_ORG`                   | Organização para todas as chamadas                                         |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` ou `TransportRelay`                 |
| `Logger`         | sem registro de logs            | `*slog.Logger`. Nunca recebe credenciais, comandos ou conteúdo de arquivos |
| `HTTPClient`     | cliente do SDK                  | Seu próprio `*http.Client`                                                 |
| `BaseURL`        | `https://ownsand.api.delino.io` | Endereço da API do OwnSand                                                 |

Um cliente é seguro para uso concorrente. Crie um cliente para o seu programa.

O SDK não lê `OWNSAND_TRANSPORT`. Apenas a CLI faz isso.

## Exemplo completo {#example}

Este programa cria um sandbox, grava um arquivo, executa um comando e exclui o sandbox. Ele precisa de um dispositivo com uma imagem base do Linux.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	client, err := ownsand.New(ownsand.Options{})
	if err != nil {
		return err
	}

	sb, err := client.CreateSandbox(ctx, ownsand.CreateSandboxParams{
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		Resources: ownsand.Resources{VCPUCount: 2, MemoryMiB: 2048, DiskGiB: 10},
		IdleTTL:   30 * time.Minute,
		MaxTTL:    8 * time.Hour,
		Labels:    map[string]string{"purpose": "example"},
	})
	if err != nil {
		return err
	}
	defer sb.Close()
	defer func() {
		if _, err := sb.Delete(context.WithoutCancel(ctx)); err != nil {
			log.Printf("delete sandbox %s: %v", sb.ID(), err)
		}
	}()

	info, err := sb.WaitStable(ctx)
	if err != nil {
		return err
	}
	if info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return fmt.Errorf("sandbox is %s (%s)", info.GetState(), info.GetEndReason())
	}

	if _, err := sb.WriteFile(ctx, "/tmp/notes.txt", strings.NewReader("hello\n"), ownsand.WriteOptions{Mode: 0o600}); err != nil {
		return err
	}
	result, err := sb.Exec(ctx, ownsand.ExecParams{
		Command: []string{"/bin/sh", "-c", "cat /tmp/notes.txt; uname -m"},
		Timeout: time.Minute,
		OnEvent: func(ev ownsand.ExecEvent) error {
			switch ev.Kind {
			case ownsand.ExecEventStdout:
				_, err := os.Stdout.Write(ev.Data)
				return err
			case ownsand.ExecEventStderr:
				_, err := os.Stderr.Write(ev.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.Kind != ownsand.ExecResultExited || result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the command did not succeed: %+v", result)
	}
	return nil
}
```

Salve o programa como `main.go`. Em seguida, defina `OWNSAND_API_KEY` e `OWNSAND_ORG` e execute:

```sh
go mod tidy
go run .
```

O programa exibe `hello` e a arquitetura do sandbox.

## Sandboxes {#sandboxes}

`CreateSandbox` verifica os parâmetros, envia a solicitação e retorna um identificador de acesso ao sandbox. Se a resposta se perder na rede, o método repete a solicitação com o mesmo ID por até 60 segundos, portanto não cria um segundo sandbox.

- Chame `WaitStable` antes de usar o sandbox. O método retorna quando o sandbox está em execução, pausado, com falha ou excluído. Ele não tem limite de tempo próprio, portanto use um contexto com prazo definido.
- Sem `MaxTTL` ou com o valor 0, o sandbox [não tem tempo de vida máximo](/pt-BR/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL` é sempre obrigatório.
- Sempre compare o estado com `SANDBOX_STATE_RUNNING`. `WaitStable` não retorna um erro quando o sandbox falha.
- Defina `Priority` e `MaxQueueWait` em `CreateSandboxParams` para enfileirar solicitações quando a capacidade estiver temporariamente indisponível. Chame `CreateSandboxParams.WarmPoolRequest` para montar uma solicitação `CreateWarmPoolRequest` correspondente.
- `client.Sandbox("", sandboxID)` retorna `(*Sandbox, error)` para um sandbox existente.
- `Pause`, `Resume`, `Snapshot`, `Get` e `Delete` são métodos do identificador de acesso.
- `Close` fecha a conexão com o dispositivo. Não exclui o sandbox nem interrompe comandos.

Um único identificador de acesso permite executar vários comandos e operações de arquivo ao mesmo tempo.

## Comandos {#commands}

`Exec` retorna quando o comando termina. `OnEvent` recebe a saída durante a execução do comando.

| `result.Kind`            | Significado                                                                     |
| ------------------------ | ------------------------------------------------------------------------------- |
| `ExecResultExited`       | O comando terminou. Consulte `ExitCode` ou `Signal`, além de `TimedOut`         |
| `ExecResultFailed`       | Não foi possível iniciar o comando. Consulte `FailureReason` e `FailureMessage` |
| `ExecResultSandboxEnded` | O sandbox foi encerrado primeiro. Consulte `EndReason`                          |

- Um código de saída diferente de 0 é um resultado, não um erro.
- Se `Incomplete` for verdadeiro, parte da saída foi perdida.
- Se você cancelar o contexto ou se `OnEvent` retornar um erro, `Exec` termina, mas o comando continua em execução no sandbox. Use `Timeout` para interromper um comando.
- Se o sandbox estiver pausado, `Exec` espera até que ele seja retomado, o seu contexto termine ou o sandbox seja encerrado. O mesmo vale para `AttachExec` em um comando que ainda não terminou. Defina `OnPaused` para saber quando a espera começa.

Para continuar acompanhando um comando a partir de outro processo, defina `ExecID` como um UUID versão 7 e armazene esse UUID. Em seguida, chame `AttachExec` com esse ID e o número de bytes que você já recebeu. O dispositivo mantém o resultado e os últimos 8 MiB de cada fluxo de saída por 10 minutos após o término do comando.

## Arquivos {#files}

| Método           | Finalidade                                                                                                   |
| ---------------- | ------------------------------------------------------------------------------------------------------------ |
| `WriteFile`      | Gravar o conteúdo de um `io.Reader` em um arquivo. `WriteOptions.Mode` define as permissões (padrão: `0644`) |
| `WriteFileBytes` | Gravar um `[]byte` em um arquivo                                                                             |
| `ReadFile`       | Ler um arquivo para um `io.Writer` e retornar o tamanho do arquivo                                           |
| `ReadFileBytes`  | Ler um arquivo para a memória                                                                                |
| `ReadFileFrom`   | Transmitir um arquivo a partir de um deslocamento (`FileReadParams`), com suporte a leituras retomáveis      |
| `OpenFileWrite`  | Abrir um identificador `*FileWrite` em blocos (`FileWriteParams`) para gravações em streaming retomáveis     |

As regras para caminhos são as mesmas [da CLI](/pt-BR/guide/ownsand/commands-and-files#copy-files).

## Outros recursos {#services}

O cliente também dá acesso a cada grupo de chamadas da API. As solicitações e respostas estão no pacote `github.com/delinoio/mono/protos/delino/ownsand/v1`.

| Método                   | Recursos                                                | Chave de API         |
| ------------------------ | ------------------------------------------------------- | -------------------- |
| `client.Sandboxes()`     | Sandboxes                                               | Sim                  |
| `client.WarmPools()`     | Pools pré-aquecidos                                     | Sim                  |
| `client.Snapshots()`     | Snapshots e modelos                                     | Sim                  |
| `client.Devices()`       | Dispositivos e política de versões do agente            | Somente leitura      |
| `client.Billing()`       | Status do faturamento                                   | Apenas `GetStatus`   |
| `client.Organizations()` | Organizações                                            | Não (apenas usuário) |
| `client.APIKeys()`       | Chaves de API da organização                            | Não (apenas usuário) |
| `client.DataPath()`      | Sinalização e retransmissão de caminho de dados próprio | Sim                  |

Este exemplo lê todas as páginas da lista de dispositivos:

```go
var pageToken string
for {
	res, err := client.Devices().List(ctx, &ownsandv1.ListDevicesRequest{PageToken: pageToken})
	if err != nil {
		return err
	}
	for _, d := range res.GetDevices() {
		fmt.Println(d.GetDeviceId(), d.GetName(), d.GetState())
	}
	if pageToken = res.GetNextPageToken(); pageToken == "" {
		break
	}
}
```

## Erros {#errors}

Os erros da API são erros do Connect. Consulte o código desses erros com `connect.CodeOf` do pacote `connectrpc.com/connect`.

```go
var dp *ownsand.DataPathError
switch {
case ownsand.IsBillingError(err):
	// Billing blocks the call. A person must correct it.
case errors.As(err, &dp):
	// The connection to the sandbox failed. The command may have run.
case connect.CodeOf(err) == connect.CodeUnavailable:
	// Temporary: no device is free, or the device is offline. Try again later.
default:
	// The same request would fail again.
}
```

- `validate.IsValidationError(err)` do pacote `github.com/delinoio/mono/go/ownsand/validate` retorna verdadeiro quando um parâmetro é inválido. Nesse caso, o SDK não enviou nenhuma solicitação.
- Após um `DataPathError`, verifique o que aconteceu antes de executar um comando novamente. Se `OutcomeUnknown` for verdadeiro, o SDK não consegue determinar se o comando terminou.
- A página [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting) explica as mensagens.

## Próximos passos

- [Comandos e arquivos](/pt-BR/guide/ownsand/commands-and-files): comportamento e limites dos comandos.
- [Rede](/pt-BR/guide/ownsand/networking): conexões diretas e o relay.
