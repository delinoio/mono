# Solução de problemas

Procure o texto ou o código de erro exibido e consulte a causa e a solução.

## Verificações iniciais

1. Execute `byoa status` em um terminal. O comando mostra se o `byoa` encontra cada agente, a versão dele e o estado do login.
2. Inicie o próprio agente, por exemplo, `claude` ou `codex`, e envie um prompt curto. Se isso falhar, o problema está no agente.
3. Em um aplicativo, consulte o [log do plugin](/pt-BR/guide/byoa/tauri#logs).

Se o agente funcionar no terminal, mas não no aplicativo, é provável que o aplicativo use outro `PATH`. Consulte [O agente está no estado "Not installed"](#not-found-in-application).

## Mensagens no aplicativo

### BYOA is not installed (o BYOA não está instalado)

O plugin não encontrou o executável `byoa`. O log contém o evento `byoa_command_not_found`.

- Se você definiu `command_path`, verifique se o caminho é absoluto, se o arquivo existe e se ele é executável. O plugin não procura em outro local.
- Verifique se `externalBin` em `tauri.conf.json` contém o nome do seu sidecar e se o código Rust usa o mesmo nome, com `.exe` no Windows.
- Se você não definiu `command_path`, instale o `byoa` em um [diretório em que o plugin faz a busca](/pt-BR/guide/byoa/tauri#search).

### BYOA needs an update (o BYOA precisa de uma atualização)

O `byoa` e o `@delino/byoa-react` usam versões principais diferentes do protocolo. Atualize o `byoa`, o plugin e os pacotes npm para a versão atual. Se você distribui o `byoa` com o aplicativo, verifique se `command_path` aponta para esse arquivo e não para uma instalação antiga.

### BYOA stopped (o BYOA parou)

O `byoa` não iniciou ou foi encerrado. Selecione **Check again** para iniciá-lo de novo. Se a mensagem reaparecer, verifique se a causa é uma das seguintes:

- **Um diretório permitido não existe.** Nesse caso, `byoa serve` é encerrado imediatamente com a mensagem `permitted directory: the directory does not exist`. Crie o diretório ou permita apenas diretórios existentes.
- **O caminho de um diretório permitido não é absoluto.** A mensagem é `permitted directory: the path is not absolute`.
- **O Windows nega acesso ao caminho de um diretório permitido.** As versões do `byoa` posteriores à 0.2.6 verificam o caminho final informado pelo Windows. Em um compartilhamento de rede, a conta do Windows pode precisar de permissão para listar e ler as pastas superiores do caminho UNC. A mensagem é `permitted directory: Windows denied access while resolving the final directory path`. Se não for possível obter essa permissão, compartilhe o próprio diretório e use esse compartilhamento.
- **Falta uma permissão.** Adicione `byoa:default` à configuração de permissões (capability) da janela. Confira o rótulo da janela nessa configuração.
- **O plugin não está registrado.** Adicione `tauri_plugin_byoa::init` ao builder.
- **O executável é de outra plataforma.** Confira o [arquivo para a sua plataforma de destino](/pt-BR/guide/byoa/distribution#files).

O log contém a mensagem do `byoa`. Você também pode executar o mesmo comando em um terminal: `byoa serve --stdio --allow-dir <directory>`.

### O agente está no estado "Not installed" {#not-found-in-application}

O programa não está em nenhum dos [locais em que o `byoa` faz a busca](/pt-BR/guide/byoa/agents#search). No macOS, um aplicativo de desktop não recebe o `PATH` do seu shell.

- Execute `command -v codex` em um terminal, usando o nome do programa do seu agente. Se o diretório não estiver na lista, instale o agente com o instalador oficial ou defina o caminho com `agent_path`.
- O caminho definido com `agent_path` ou `--agent-path` deve ser absoluto. Se estiver incorreto, o `byoa` informa "not installed" e não procura em outro local.

### Version ... is too old (a versão é muito antiga)

Execute o [comando de atualização do agente](/pt-BR/guide/byoa/agents#install) e selecione **Check again**. Se houver duas instalações, o `byoa` usa a primeira que aparece em `PATH`. Atualize essa instalação ou selecione a outra com `agent_path`.

### Aparece "Not logged in", embora você já tenha entrado

- Selecione **Check again**. A lista não é atualizada automaticamente.
- Verifique se você entrou na mesma instalação e com a mesma conta de usuário do sistema operacional.
- Uma variável de ambiente do seu shell, como uma chave de API ou um diretório de configuração alternativo, não fica disponível para um aplicativo iniciado pela área de trabalho.

### The login state is unknown (o estado do login é desconhecido)

O agente não respondeu à consulta sobre o login a tempo ou forneceu uma resposta que o `byoa` não consegue ler. Inicie o próprio agente e conclua a configuração inicial. Depois, selecione **Check again**.

### Open login page não faz nada

Em uma janela do Tauri, `window.open` não tem efeito. Passe `openUrl` para `ByoaProvider`, usando, por exemplo, a função de `@tauri-apps/plugin-opener`, e adicione a permissão `opener:default`. O BYOA abre apenas páginas `https`.

### Os componentes estão sem estilos

Importe `@delino/byoa-react/styles.css`. Os componentes sem estilização de `Agent`, `Login`, `Setup` e `Run` não incluem estilos.

## Códigos de erro {#error-codes}

Em TypeScript, os códigos são valores do enum `ErrorCode`. No protocolo, eles têm o prefixo `ERROR_CODE_`.

| Código                     | Causa                                                                                                                                                                                                                                             | Solução                                                                                                                                                       |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `INTERNAL`                 | Um defeito no BYOA.                                                                                                                                                                                                                               | [Relate o problema](https://github.com/delinoio/mono/issues/new) e inclua o log.                                                                              |
| `INVALID_REQUEST`          | Um campo tem um valor inválido: um prompt vazio, um diretório inexistente, um caminho relativo, um modelo desconhecido ou uma sessão que já tem uma execução ativa. No protocolo, também pode ser uma linha malformada.                           | Verifique o prompt, o diretório e o modelo. Aguarde o término da execução ativa.                                                                              |
| `UNSUPPORTED_REQUEST`      | Esta versão do `byoa` não reconhece a solicitação.                                                                                                                                                                                                | Atualize o `byoa`.                                                                                                                                            |
| `UNSUPPORTED_PROTOCOL`     | Esta versão do `byoa` não é compatível com a versão principal do protocolo.                                                                                                                                                                       | Use versões compatíveis do `byoa` e do cliente.                                                                                                               |
| `UNSUPPORTED_FEATURE`      | O agente não oferece esse método de login ou a opção de logout, ou esta versão do `byoa` não reconhece o agente.                                                                                                                                  | Use um dos métodos de `loginMethods`. Entre no Claude Code e no OpenCode com os comandos próprios de cada um.                                                 |
| `NOT_FOUND`                | A sessão, a execução, a solicitação de permissão ou a opção não existe.                                                                                                                                                                           | Para uma sessão, use o agente e o diretório da primeira execução ou inicie uma nova sessão. Ignore o erro se a solicitação de permissão já estiver encerrada. |
| `LOGIN_IN_PROGRESS`        | Há um login ou logout do mesmo agente em andamento nesta conexão.                                                                                                                                                                                 | Conclua ou cancele a operação.                                                                                                                                |
| `CANCELLED`                | O usuário ou o aplicativo cancelou a solicitação.                                                                                                                                                                                                 | Nenhuma ação necessária.                                                                                                                                      |
| `AGENT_NOT_INSTALLED`      | O `byoa` não encontrou o programa.                                                                                                                                                                                                                | [Instale o agente](/pt-BR/guide/byoa/agents#install).                                                                                                         |
| `AGENT_INCOMPATIBLE`       | A versão do programa é anterior à versão mínima ou é uma versão do OpenCode que o `byoa` não consegue configurar para solicitar permissão.                                                                                                        | Atualize o agente. No caso de uma nova versão principal do OpenCode, atualize o `byoa`.                                                                       |
| `LOGIN_REQUIRED`           | O agente não está conectado ou o login expirou.                                                                                                                                                                                                   | Entre novamente.                                                                                                                                              |
| `LOGIN_FAILED`             | O fornecedor rejeitou o login ou o usuário não o concluiu a tempo.                                                                                                                                                                                | Tente novamente. Se houver outra falha, entre pelo próprio agente para ver a mensagem dele.                                                                   |
| `USAGE_LIMIT_REACHED`      | O limite de uso do plano ou da conta da API foi atingido.                                                                                                                                                                                         | Aguarde até o horário indicado em `retryTime`, se definido, ou use outro agente.                                                                              |
| `DIRECTORY_NOT_ALLOWED`    | A política não permite o diretório de trabalho. Um link simbólico pode apontar para outro diretório. Nas versões do `byoa` posteriores à 0.2.6, um diretório inexistente ou um arquivo fora dos diretórios permitidos também retorna este código. | Permita o diretório com `allow_directory` e abra uma nova conexão.                                                                                            |
| `AUTO_APPROVE_NOT_ALLOWED` | A política não permite a aprovação automática.                                                                                                                                                                                                    | Inicie a execução sem aprovação automática ou chame `allow_auto_approve()`.                                                                                   |
| `AGENT_FAILED`             | O processo do agente falhou, foi encerrado ou enviou dados que o `byoa` não consegue ler.                                                                                                                                                         | Consulte [O agente falhou](#agent-failed).                                                                                                                    |

Um `ByoaError` sem código significa que a conexão com o `byoa` foi encerrada antes da resposta.

## O agente falhou {#agent-failed}

O `byoa` descarta a saída de erro do agente porque ela pode conter prompts e caminhos. A mensagem do `byoa` indica apenas a etapa que falhou:

| Mensagem                                                                                                             | Causa                                                                                                                                                          |
| -------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `<program> did not start`                                                                                            | O sistema operacional não conseguiu iniciar o programa. Verifique as permissões do programa e, no caso de uma instalação via npm, se o `node` está disponível. |
| `the agent did not answer <step> in time`                                                                            | O programa iniciou, mas não respondeu, por exemplo, porque está aguardando a configuração inicial.                                                             |
| `the agent rejected <step> with error <number>`                                                                      | O agente retornou um erro. O Grok, o Antigravity e o OpenCode também informam dessa forma que um limite de uso foi atingido.                                   |
| `the agent process ended during <step>`                                                                              | O programa foi encerrado, por exemplo, após uma falha ou uma atualização.                                                                                      |
| `claude ended without a result`                                                                                      | O Claude Code parou antes do fim do turno. Uma causa possível é um arquivo de configurações incorreto.                                                         |
| `codex could not complete the turn`, `claude could not complete the turn`                                            | A solicitação ao modelo falhou, por exemplo, devido a um problema de rede.                                                                                     |
| `the agent ended the turn before it was complete`                                                                    | O agente encerrou o turno sem apresentar um resultado.                                                                                                         |
| `OPENCODE_CONFIG_CONTENT is not a valid JSON configuration`, `OPENCODE_PERMISSION is not a valid JSON configuration` | Corrija ou remova essa variável de ambiente.                                                                                                                   |

Para descobrir a causa, execute o próprio agente no mesmo diretório e com o mesmo prompt.

O BYOA não repete a execução. Verifique seus arquivos antes de iniciar outra execução, pois o agente pode ter alterado alguns deles.

## Mensagens da linha de comando

| Mensagem                                                                                  | Solução                                                                                                                                              |
| ----------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Claude Code has its own login; run: claude auth login`                                   | Execute o comando indicado na mensagem. O OpenCode exibe uma mensagem semelhante.                                                                    |
| `unknown agent "<name>"`                                                                  | Use `codex`, `claude-code`, `grok`, `antigravity` ou `opencode`.                                                                                     |
| `must be <agent>=<path> with a known agent`                                               | Corrija o valor de `--agent-path`, por exemplo, `claude-code=/usr/local/bin/claude`.                                                                 |
| `agy does not support this login method`                                                  | Execute `byoa login antigravity` sem `--device-code`.                                                                                                |
| `log out with the claude command`                                                         | Execute `claude auth logout`.                                                                                                                        |
| `opencode does not support a logout`                                                      | Execute `opencode auth logout`.                                                                                                                      |
| `Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.`        | Execute o `byoa` em um terminal com o prompt como argumento ou leia o aviso sobre [aprovação automática](/pt-BR/guide/byoa/runs#automatic-approval). |
| `the agent asks for permission and gives no option to reject it, so byoa stopped the run` | Execute o `byoa` em um terminal para que você possa responder.                                                                                       |
| `serve needs --stdio and takes no argument`                                               | Inicie `byoa serve --stdio`.                                                                                                                         |

## A compilação falha

- **O Cargo não consegue selecionar uma versão de `tauri`.** O plugin exige exatamente a versão `3.0.0-alpha.7` de `tauri`. Defina essa versão em `Cargo.toml`. O Tauri 2 não funciona.
- **O npm informa um conflito com `@tauri-apps/api`.** Instale `@tauri-apps/api@3.0.0-alpha.4`. A versão `latest` é para o Tauri 2.
- **A compilação informa que um caminho de recurso em `binaries/` não existe.** Obtenha o arquivo `byoa` para a plataforma de destino da compilação. O nome do arquivo deve terminar com o identificador da plataforma de destino.
- **O Rust informa que a edição ou a versão não é compatível.** Atualize o Rust para a versão 1.95 ou posterior.
- **O TypeScript não encontra `@delino/byoa-react`.** Defina `moduleResolution` como `bundler` ou `nodenext`.

## Obter ajuda

[Abra uma issue no GitHub](https://github.com/delinoio/mono/issues/new). Inclua a saída de `byoa version`, o nome e a versão do agente, o sistema operacional, o código de erro e o log. Remova nomes de contas e dados privados.
