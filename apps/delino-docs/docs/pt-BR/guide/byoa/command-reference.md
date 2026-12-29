# Referência de comandos

Esta página lista os comandos, as opções, os códigos de saída e as variáveis de ambiente do `byoa`. Para as tarefas mais comuns, consulte [Linha de comando](/pt-BR/guide/byoa/command-line).

`byoa <command> --help` exibe as opções de um comando. As opções podem vir antes ou depois dos argumentos. `--flag value` e `--flag=value` são equivalentes. Depois de `--`, tudo é tratado como argumento.

Os nomes dos agentes são `codex`, `claude-code`, `grok`, `antigravity` e `opencode`.

## Opções de todos os comandos

Estas opções funcionam com `status`, `login`, `logout`, `run` e `serve`:

| Opção                         | Padrão                                   | Finalidade                                                                                          |
| ----------------------------- | ---------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `--agent-path <agent>=<path>` | [Busca](/pt-BR/guide/byoa/agents#search) | Usa este executável para o agente. O caminho deve ser absoluto. Repita a opção para outros agentes. |
| `--log-level <level>`         | `warn` e `info` para `serve`             | O nível de log em stderr: `debug`, `info`, `warn` ou `error`.                                       |

## byoa status

```sh
byoa status [--json]
```

Exibe uma linha para cada agente com seu nome, versão e estado.

| Opção    | Padrão     | Finalidade                                                                                      |
| -------- | ---------- | ----------------------------------------------------------------------------------------------- |
| `--json` | Desativada | Exibe um único objeto JSON com o [estado dos agentes](/pt-BR/guide/byoa/protocol#agent-status). |

O código de saída é 0 mesmo quando nenhum agente está pronto.

## byoa login

```sh
byoa login [--device-code] <agent>
```

Inicia o login do agente, exibe a página ou o código em stderr e aguarda a conclusão do login.

| Opção           | Padrão                                   | Finalidade                                                       |
| --------------- | ---------------------------------------- | ---------------------------------------------------------------- |
| `--device-code` | Desativada. O Grok sempre usa um código. | Entra com um código de uso único. Funciona com `codex` e `grok`. |

Para `claude-code` e `opencode`, o comando falha e exibe o comando de login do agente.

## byoa logout

```sh
byoa logout <agent>
```

Encerra a sessão do agente em todos os programas que usam a mesma instalação. Funciona com `codex`, `grok` e `antigravity`. Não solicita confirmação.

## byoa run

```sh
byoa run [flags] <prompt>
```

Executa um turno. A resposta vai para stdout e todo o restante vai para stderr. Vários argumentos formam um único prompt, com espaços entre eles. O prompt `-` lê stdin até o fim.

| Opção                            | Padrão             | Finalidade                                             |
| -------------------------------- | ------------------ | ------------------------------------------------------ |
| `--agent`                        | `codex`            | O agente.                                              |
| `--dir`                          | O diretório atual  | O diretório de trabalho. O caminho pode ser relativo.  |
| `--model`                        | O padrão do agente | O nome do modelo do agente.                            |
| `--session`                      | Uma nova sessão    | Continua a sessão com este ID.                         |
| `--auto-approve`                 | Desativada         | Permite que o agente aja sem pedir permissão.          |
| `--allow-codex-persistent-rules` | Desativada         | Oferece aprovações permanentes para comandos do Codex. |
| `--no-color`                     | Desativada         | Exibe a saída sem cores.                               |

O `byoa` só solicita permissão quando stdin e stderr são terminais e stdin não contém o prompt. Caso contrário, rejeita a solicitação. Quando o agente não oferece a opção de rejeitá-la, o `byoa` interrompe a execução com um erro.

Com `--allow-codex-persistent-rules`, você pode aprovar o prefixo completo do comando exibido na opção. O Codex salva a aprovação de forma permanente para todas as sessões e projetos, inclusive para comandos correspondentes com argumentos adicionais.

O `byoa` remove os caracteres de controle do texto de um agente antes de exibi-lo. Quando uma descrição tem várias linhas, cada linha após a primeira começa com `|`.

## byoa serve

```sh
byoa serve --stdio [flags]
```

Disponibiliza o [protocolo](/pt-BR/guide/byoa/protocol) para um aplicativo por meio de stdin e stdout até que stdin seja fechado.

| Opção                            | Padrão                                 | Finalidade                                                                                                                     |
| -------------------------------- | -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `--stdio`                        | Obrigatória                            | Usa stdin e stdout.                                                                                                            |
| `--allow-dir <directory>`        | Nenhum. Nenhuma execução pode começar. | Permite execuções neste diretório e em seus subdiretórios. O caminho deve ser absoluto. Repita a opção para outros diretórios. |
| `--allow-auto-approve`           | Desativada                             | Permite execuções em que o agente age sem pedir permissão.                                                                     |
| `--allow-codex-persistent-rules` | Desativada                             | Permite que os usuários aprovem prefixos de comandos do Codex de forma permanente.                                             |
| `--deny-codex-persistent-rules`  | Desativada                             | Mantém as aprovações permanentes do Codex desativadas e exige um executável compatível com a opção.                            |

Um executável antigo rejeita qualquer uma das duas opções antes de atender a solicitações. Ao configurar a política do aplicativo host, escolha uma das duas opções. Passar ambas gera um erro de uso.

## byoa version

```sh
byoa version
```

Exibe apenas a versão, por exemplo, `0.2.6`. `byoa --version` faz o mesmo.

## Códigos de saída {#exit-codes}

| Código | Significado                                                                                                                                                |
| ------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0      | O comando foi executado com sucesso.                                                                                                                       |
| 1      | O comando falhou. Para `run`, isso inclui uma solicitação recusada, um limite do próprio agente atingido e um turno encerrado após a rejeição de uma ação. |
| 2      | Os argumentos estão incorretos, por exemplo, um nome de agente desconhecido.                                                                               |
| 130    | Você interrompeu o comando, por exemplo, com Ctrl+C.                                                                                                       |

O primeiro Ctrl+C interrompe o agente e depois o `byoa`. Um segundo Ctrl+C encerra o `byoa` imediatamente.

## Variáveis de ambiente

| Variável   | Efeito                                                       |
| ---------- | ------------------------------------------------------------ |
| `NO_COLOR` | Quando não está vazia, o `byoa run` exibe a saída sem cores. |
| `PATH`     | O primeiro local onde o `byoa` procura os agentes.           |

O `byoa` não tem arquivo de configuração nem variáveis próprias. Ele passa todo o seu ambiente para o agente, portanto uma variável do agente, como `ANTHROPIC_API_KEY`, também funciona em uma execução. Ele também adiciona ao `PATH` o diretório do agente e os [diretórios de instalação habituais](/pt-BR/guide/byoa/agents#search).

O BYOA define a variável `OPENCODE_PERMISSION` ou `OPENCODE_CONFIG_CONTENT` para o [OpenCode](/pt-BR/guide/byoa/agents#opencode).
