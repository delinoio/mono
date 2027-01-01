# Referência de comandos

O `delino-gateway` reúne o servidor e a ferramenta de gerenciamento em um único executável. O comando `init` e o campo `ExpiresAt` de `service.create` foram adicionados na versão 0.3.0. Estes recursos exigem a versão 0.4.0 ou posterior: `setup`, `whoami`, `logout`, as opções `--save` e `--token`, as ações para análises de preços e os campos `CachedUSD`, `CacheWriteUSD`, `Tiers` e `Clear`. `actions` e as ações para contas e pools exigem a versão 0.5.0 ou posterior. `account` e `skill` exigem a versão 0.6.0 ou posterior. `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` exige a versão 0.7.0 ou posterior.

## Comandos

| Comando                                                                | Função                                                                                                           |
| ---------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `delino-gateway serve`                                                 | Inicia o servidor. Lê as [configurações](/pt-BR/guide/gateway/settings).                                         |
| `delino-gateway bootstrap <email>`                                     | Cria o proprietário de uma nova instalação uma única vez. Conecta-se diretamente ao banco de dados.              |
| `delino-gateway init [<directory>]`                                    | Grava os arquivos de uma [instalação com Docker Compose](/pt-BR/guide/gateway/docker-compose).                   |
| `delino-gateway login <email>`                                         | Entra e exibe uma sessão pessoal.                                                                                |
| `delino-gateway whoami`                                                | Verifica o [login salvo](#saved-login) e mostra a conta e o espaço de trabalho associados.                       |
| `delino-gateway logout`                                                | Encerra a sessão e exclui o login salvo.                                                                         |
| `delino-gateway rpc <action> [--input <file>]`                         | Executa uma [ação de gerenciamento](#actions).                                                                   |
| `delino-gateway actions [<action>]`                                    | Lista as ações de gerenciamento ou mostra o esquema de entrada e um exemplo de uma ação.                         |
| `delino-gateway setup <client> --model <alias>`                        | Configura o [Claude Code, o Codex ou o OpenCode](/pt-BR/guide/gateway/applications#coding-agents) para um alias. |
| `delino-gateway account connect <service> --name <name> --pool <pool>` | Conecta uma das [suas próprias contas](/pt-BR/guide/gateway/account-pools#connect).                              |
| `delino-gateway account list`                                          | Lista as contas com o status e a próxima etapa.                                                                  |
| `delino-gateway account status [<name>]`                               | Mostra o plano, as janelas de uso e todas as próximas etapas.                                                    |
| `delino-gateway account reconnect <name>`                              | Substitui a chave de uma conta.                                                                                  |
| `delino-gateway account remove <name>`                                 | Exclui uma conta do gateway.                                                                                     |
| `delino-gateway account help`                                          | Mostra todas as opções dos comandos `account`.                                                                   |
| `delino mcp [--allow <level>]`                                         | Executa o [servidor MCP](/pt-BR/guide/gateway/ai-agents) para um agente de IA.                                   |
| `delino mcp install <client>`                                          | Registra o servidor MCP no Claude Code, no Codex ou no OpenCode.                                                 |
| `delino-gateway skill`                                                 | Mostra a [habilidade para agentes](/pt-BR/guide/gateway/ai-agents#skill).                                        |
| `delino-gateway skill install <client>`                                | Instala a habilidade para agentes em um cliente.                                                                 |
| `delino-gateway cloud login`                                           | Entra no [Gateway Cloud](/pt-BR/guide/gateway/cloud) e exibe um token de acesso.                                 |
| `delino-gateway cloud whoami`                                          | Verifica o login salvo do Gateway Cloud.                                                                         |
| `delino-gateway cloud logout`                                          | Revoga e exclui o login salvo do Gateway Cloud.                                                                  |
| `delino-gateway cloud rpc <action> [--input <file>]`                   | Executa uma ação de gerenciamento no Gateway Cloud.                                                              |
| `delino-gateway cloud register <name>`                                 | Registra uma instalação para o Hybrid.                                                                           |
| `delino-gateway cloud list`                                            | Lista suas instalações.                                                                                          |
| `delino-gateway cloud get <id> [<before-unix>]`                        | Mostra a política, o status e o uso de uma instalação.                                                           |
| `delino-gateway cloud publish <id> <expected-version> --input <file>`  | Publica uma política.                                                                                            |
| `delino-gateway cloud rotate <id>`                                     | Substitui as credenciais de uma instalação.                                                                      |
| `delino-gateway cloud revoke <id>`                                     | Encerra um registro permanentemente.                                                                             |
| `delino-gateway version`                                               | Exibe a versão.                                                                                                  |
| `delino-gateway help`                                                  | Exibe a lista de comandos.                                                                                       |

Após um comando `delino-gateway`, as opções `-h`, `--help` e `--version` apenas exibem a ajuda ou a versão, e o comando não é executado. `delino mcp` oferece suporte a `-h` e `--help`, mas não a `--version`.

`<client>` é `claude-code`, `codex` ou `opencode`. Para o Gateway Cloud, adicione `--cloud` a `setup`, `account`, `delino mcp` e `delino mcp install`.

## Opções

| Opção              | Padrão                                                                     | Significado                                                                                                                                                                                |
| ------------------ | -------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--input <file>`   | `{}`                                                                       | Arquivo com um único objeto JSON de até 64 MiB. `-` lê a entrada padrão. Somente para `rpc`, `cloud rpc` e `cloud publish`. O gateway também limita a [requisição](#api) que o transporta. |
| `--save`           | Desativada                                                                 | Salva o login. Somente para `login` e `cloud login`.                                                                                                                                       |
| `--token`          | Desativada                                                                 | Lê o token de uma conta de serviço da entrada padrão. Somente para `login` e `cloud login`, com `--save`.                                                                                  |
| `--cloud`          | Desativada                                                                 | Usa o Gateway Cloud e o login dele. Somente para `setup`, `account`, `delino mcp` e `delino mcp install`.                                                                                  |
| `--dry-run`        | Desativada                                                                 | Mostra as alterações sem gravar nada. Somente para `init`, `setup`, `delino mcp install` e `skill install`.                                                                                |
| `--undo`           | Desativada                                                                 | Restaura o estado anterior. Somente para `setup`, `delino mcp install` e `skill install`.                                                                                                  |
| `--json`           | Desativada                                                                 | Exibe o resultado e os erros em JSON. Somente para comandos `delino-gateway`; `delino mcp install` usa `--output json`, e `delino mcp` não oferece suporte a saída em JSON.                |
| `--url <url>`      | `DELINO_GATEWAY_URL`, o servidor do login salvo ou `http://127.0.0.1:8080` | Endereço do gateway. Para os comandos `cloud` e com `--cloud`, o padrão é `https://gateway.api.delino.io`.                                                                                 |
| `--workspace <id>` | `DELINO_GATEWAY_WORKSPACE` ou o espaço de trabalho do login salvo          | Espaço de trabalho da ação. Os comandos `cloud` não usam a variável.                                                                                                                       |

O endereço deve usar HTTPS. HTTP funciona apenas com um endereço IP de loopback, como `127.0.0.1`. O nome `localhost` não é aceito.

## Variáveis de ambiente

| Variável                               | Significado                                                                                                                                                                    |
| -------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_URL`                   | Endereço da sua instalação para `login`, `rpc` e os outros comandos de gerenciamento.                                                                                          |
| `DELINO_GATEWAY_TOKEN`                 | Token de uma sessão pessoal ou de uma conta de serviço para comandos como `rpc`, `actions`, `account` e `delino mcp`. Sem ele, os comandos usam o [login salvo](#saved-login). |
| `DELINO_GATEWAY_WORKSPACE`             | ID do espaço de trabalho para esses comandos.                                                                                                                                  |
| `DELINO_GATEWAY_PASSWORD`              | Senha para `bootstrap` e `login`. Se a variável não estiver definida, envie a senha por um pipe.                                                                               |
| `DELINO_GATEWAY_KEY`                   | Chave virtual para `setup`.                                                                                                                                                    |
| `DELINO_GATEWAY_PROVIDER_KEY`          | Chave do provedor para `account connect` e `account reconnect`.                                                                                                                |
| `DELINO_GATEWAY_CLOUD_TOKEN`           | Token de acesso ou token de serviço para os comandos `cloud` e para `--cloud`.                                                                                                 |
| `DELINO_GATEWAY_CLOUD_ORGANIZATION_ID` | ID da sua organização no Gateway Cloud. A CLI o envia com as solicitações ao Gateway Cloud.                                                                                    |
| `DELINO_GATEWAY_LOGTO_ENDPOINT`        | Endpoint de login para `cloud login`.                                                                                                                                          |
| `DELINO_GATEWAY_LOGTO_APP_ID`          | ID do aplicativo para `cloud login`.                                                                                                                                           |
| `DELINO_GATEWAY_LOGIN_STORE`           | `keychain` (padrão) ou `file`. Local de armazenamento de um [login salvo](#saved-login).                                                                                       |
| `NO_COLOR`                             | Qualquer valor desativa as cores nas mensagens de erro.                                                                                                                        |

O comando nunca solicita uma senha no terminal. Ele só armazena o login com `--save`.

## Salvar um login {#saved-login}

Com `--save`, os comandos seguintes usam o login, o servidor e o espaço de trabalho associados sem precisar de variáveis de ambiente:

```bash
read -rs -p 'Password: ' password
printf '%s\n' "$password" |
  delino-gateway login <email> --save --url https://gateway.example.org
unset password
delino-gateway whoami
delino-gateway rpc policy.get
```

Uma sessão pessoal termina após 12 horas. Para um agente de IA ou outro programa, salve o token de uma [conta de serviço](/pt-BR/guide/gateway/access#service-accounts). O comando lê o token da entrada padrão:

```sh
delino-gateway login --token --save --url https://gateway.example.org < <token-file>
```

- A CLI armazena o login no chaveiro do sistema operacional. Se não houver um chaveiro disponível para uso, ela grava o token sem criptografia em `delino-gateway/logins.json` no seu diretório de configuração, por exemplo, `~/.config`, e avisa você. Somente o seu usuário pode ler o arquivo.
- Em um computador em que o chaveiro esteja bloqueado, por exemplo, durante uma tarefa agendada, defina `DELINO_GATEWAY_LOGIN_STORE=file` ao entrar.
- A CLI envia o token apenas para a URL para a qual você o salvou. `DELINO_GATEWAY_TOKEN` tem prioridade sobre um login salvo.
- `whoami` verifica o login e mostra o servidor, a conta, o espaço de trabalho e a data de expiração. Nunca mostra um token.
- `logout` encerra a sessão no servidor e exclui o login salvo. Não revoga o token de uma conta de serviço.
- `cloud login`, `cloud whoami` e `cloud logout` fazem o mesmo para o [Gateway Cloud](/pt-BR/guide/gateway/cloud#sign-in).

## Manter uma sessão no terminal {#session}

```bash
export DELINO_GATEWAY_URL=https://gateway.example.org
read -rs -p 'Password: ' password
session="$(printf '%s\n' "$password" | delino-gateway login <email> --json)"
export DELINO_GATEWAY_TOKEN="$(printf '%s\n' "$session" | jq -er '.Token')"
export DELINO_GATEWAY_WORKSPACE="$(printf '%s\n' "$session" | jq -er '.Workspace')"
unset password session
```

A sessão expira após 12 horas. `login` seleciona seu primeiro espaço de trabalho. Para listar todos os seus espaços de trabalho, use `delino-gateway rpc identity.list`. Para programas, use o token de uma [conta de serviço](/pt-BR/guide/gateway/access#service-accounts).

## Saída e código de saída

- Os resultados são enviados para a saída padrão e os erros para a saída de erro padrão.
- Sem `--json`, a saída começa com o `Request ID` da operação e mostra um campo por linha. Uma lista vazia exibe `No results.`
- Se uma entrada estiver incorreta, o erro conterá uma `message`, o `field` e, muitas vezes, um `hint`. `field` é um caminho na entrada, como `/Routes/0/Provider`.
- O código de saída é 0 em caso de sucesso e 1 em caso de qualquer erro.
- Cada chamada tem um limite de tempo de dois minutos. O comando nunca repete uma chamada.

Se a conexão cair durante uma alteração, consulte o estado atual ou o [log de auditoria](/pt-BR/guide/gateway/access#audit) antes de enviar a alteração novamente.

## Ações de gerenciamento {#actions}

Envie os campos como um único objeto JSON. Os nomes dos campos começam com letra maiúscula. Uma ação de listagem retorna todas as entradas do espaço de trabalho, sem paginação.

A coluna **Permissão** indica a [permissão](/pt-BR/guide/gateway/access#roles) necessária no espaço de trabalho.

O gateway pode descrever suas próprias ações. Os dois comandos usam o seu [login salvo](#saved-login) ou `DELINO_GATEWAY_TOKEN`. O primeiro comando lista todas as ações com a permissão, e o segundo mostra o esquema de entrada e um exemplo de uma ação:

```bash
delino-gateway actions
delino-gateway actions alias.set
```

Com `--json`, a descrição também mostra quais campos contêm um segredo e se uma ação está disponível e é destrutiva.

### Provedores e modelos

| Ação                | Permissão     | Entrada                                                                                                                                                                                                    |
| ------------------- | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `catalog.search`    | `view`        | `Query`                                                                                                                                                                                                    |
| `provider.list`     | `view`        | Nenhuma                                                                                                                                                                                                    |
| `provider.set`      | `manage_keys` | [Campos do provedor](/pt-BR/guide/gateway/providers#fields), `CreateOnly`                                                                                                                                  |
| `provider.delete`   | `manage_keys` | `Name`                                                                                                                                                                                                     |
| `credential.list`   | `view`        | Nenhuma                                                                                                                                                                                                    |
| `credential.set`    | `manage_keys` | `Name`, `Provider`, `Secret` ou `Ref` e [restrições](/pt-BR/guide/gateway/providers#restrict). Para [sua própria conta](/pt-BR/guide/gateway/account-pools#plan), também `OwnAccount`, `Plan`, `ExpiresAt` |
| `credential.revoke` | `manage_keys` | `Name`                                                                                                                                                                                                     |
| `account.connect`   | `manage_keys` | `Service`, `Name`, `Pool`, `Secret` ou `Ref`, `OwnAccount`, `Tier`, `Plan`, `ExpiresAt`                                                                                                                    |
| `account.usage`     | `view`        | Nenhuma                                                                                                                                                                                                    |
| `pool.list`         | `view`        | Nenhuma                                                                                                                                                                                                    |
| `pool.set`          | `manage_keys` | `Name`, `Strategy`, `Members`, `Models`                                                                                                                                                                    |
| `pool.delete`       | `manage_keys` | `Name`                                                                                                                                                                                                     |
| `model.sync`        | `manage_keys` | `Provider`, `Key`                                                                                                                                                                                          |
| `model.list`        | `view`        | `Provider`                                                                                                                                                                                                 |
| `model.status`      | `view`        | `Provider`                                                                                                                                                                                                 |
| `model.set`         | `manage`      | `Provider`, `ID`, `InputUSD`, `OutputUSD`, `CachedUSD`, `CacheWriteUSD`, `Tiers`, `Context`, `Features`, `RetiresAt`, `Deprecated`, `Replacement`, `Clear`                                                 |
| `model.review`      | `view`        | `Provider`, `All`. Lista as [alterações de preço](/pt-BR/guide/gateway/providers#price-review) pendentes                                                                                                   |
| `model.resolve`     | `manage`      | `Provider`, `ID`, `Proposal`, `Decision`: `accept` ou `keep`                                                                                                                                               |
| `model.compare`     | `view`        | `Models`: lista de 2 a 32 objetos com `Provider` e `ID`                                                                                                                                                    |
| `model.retirements` | `view`        | `Days` de 0 a 3650, `Provider`                                                                                                                                                                             |

### Aliases, políticas e configuração

| Ação                   | Permissão                | Entrada                                                                                                        |
| ---------------------- | ------------------------ | -------------------------------------------------------------------------------------------------------------- |
| `alias.list`           | `view`                   | Nenhuma                                                                                                        |
| `alias.set`            | `manage`                 | `Name`, `Routes`, `Rules`, `Strategy`, `LocalOnly`                                                             |
| `alias.delete`         | `manage`                 | `Name`                                                                                                         |
| `simulate`, `estimate` | `use`                    | `Key`, `Model`, `Text` ou `Body` e `Path`, `MaxTokens`, `IP`, `Task`, `Session`, `Run`, `Customer`, `Priority` |
| `policy.get`           | `view`                   | `Key`, `Customer`                                                                                              |
| `policy.set`           | `manage`                 | `Key` ou `Customer`, `Access`, `Limits`, `Guard`, `Priorities`, `TrustedCustomer`                              |
| `config.get`           | `view`                   | Nenhuma                                                                                                        |
| `config.preview`       | `manage`                 | `YAML`                                                                                                         |
| `config.apply`         | `manage` e `manage_keys` | `YAML`, `Confirmation`                                                                                         |
| `config.history`       | `view`                   | Nenhuma                                                                                                        |
| `config.rollback`      | `manage` e `manage_keys` | `Version`, `Confirmation`                                                                                      |
| `config.import`        | `manage`                 | `YAML`                                                                                                         |
| `cache.invalidate`     | `manage`                 | Nenhuma                                                                                                        |
| `backup.create`        | `view` e `manage_keys`   | `Password`                                                                                                     |
| `backup.restore`       | `manage` e `manage_keys` | `Password`, `Archive`, `Confirmation`, `SourceWorkspace`, `GrantMappings`                                      |

### Chaves virtuais e execuções

| Ação                      | Permissão        | Entrada                                                                               |
| ------------------------- | ---------------- | ------------------------------------------------------------------------------------- |
| `key.list`                | `view`           | Nenhuma                                                                               |
| `key.issue`               | `manage` e `use` | `Name`, `Owner`, `Models`, `Providers`, `Requests`, `Tokens`, `MicroUSD`, `ExpiresAt` |
| `key.update`              | `manage`         | `KeyID` e os campos a alterar                                                         |
| `key.rotate`              | `manage` e `use` | `KeyID`, `OverlapSeconds`                                                             |
| `key.schedule`            | `manage` e `use` | `KeyID`, `At`, `Destination`, `OverlapSeconds`                                        |
| `key.cancel`              | `manage`         | `KeyID`                                                                               |
| `key.derive`              | `manage` e `use` | `KeyID`, `ExpiresAt`, `Name`, `RunID` e os limites de `key.issue`                     |
| `key.revoke`              | `manage`         | `KeyID`, `VersionID`                                                                  |
| `run.start`               | `use`            | `KeyID`, `ParentID`, `Runtime`, `Requests`, `Tokens`, `MicroUSD`                      |
| `run.list`                | `view`           | Nenhuma                                                                               |
| `run.get`                 | `view`           | `RunID`                                                                               |
| `tool.record`             | `use`            | `RunID`, `RequestID`, `CallID`, `Name`, `DurationMS`, `Outcome`, `Rule`               |
| `run.stop`, `run.confirm` | `manage`         | `RunID`                                                                               |

### Solicitações, uso e monitoramento

| Ação                                         | Permissão | Entrada                                                                                       |
| -------------------------------------------- | --------- | --------------------------------------------------------------------------------------------- |
| `request.list`                               | `view`    | Nenhuma                                                                                       |
| `request.get`                                | `view`    | `ID`                                                                                          |
| `playground`                                 | `use`     | `Token`, `Models`, `Text`, `Confirm`                                                          |
| `shadow.compare`                             | `view`    | `From`, `To`                                                                                  |
| `video.cancel`                               | `manage`  | `ID`, `Key`, `RunID`                                                                          |
| `usage.get`, `usage.list`                    | `view`    | `From`, `To`, `GroupBy` e [filtros](/pt-BR/guide/gateway/usage#group)                         |
| `usage.reconcile`                            | `manage`  | `ID`, `ChargeUSD`, `Input`, `Output`                                                          |
| `billing.get`                                | `view`    | `Account`, `Provider`, `From`, `To`, `Currency`                                               |
| `billing.set`                                | `manage`  | Os campos de `billing.get` e `MicroUSD`                                                       |
| `budget.alerts`, `status.get`, `monitor.get` | `view`    | Nenhuma                                                                                       |
| `monitor.configure`                          | `manage`  | `Rules`, `Publish`                                                                            |
| `monitor.replay`                             | `manage`  | `ID`                                                                                          |
| `audit.list`                                 | `manage`  | Nenhuma. Sem um espaço de trabalho, somente o proprietário da instalação pode usar esta ação. |

### Contas e acesso

Estas ações não exigem um espaço de trabalho. O gateway verifica sua função na organização ou na equipe informada na entrada.

| Ação                            | Quem pode usar                       | Entrada                                             |
| ------------------------------- | ------------------------------------ | --------------------------------------------------- |
| `login`                         | Qualquer pessoa                      | `Email`, `Password`                                 |
| `accept`, `reset`               | Uma pessoa com o token de uso único  | `Token`, `Password`                                 |
| `oidc.login`                    | Uma pessoa com uma conta vinculada   | `Token`                                             |
| `oidc.link`                     | Sua conta                            | `Token`                                             |
| `identity.list`, `session.list` | Sua conta                            | Nenhuma                                             |
| `action.describe`               | Qualquer pessoa conectada            | `Action`                                            |
| `session.revoke`                | Sua conta                            | `ID`                                                |
| `organization.create`           | Proprietário da instalação           | `Name`                                              |
| `team.create`                   | `manage` na organização              | `Name`, `Organization`                              |
| `workspace.create`              | `manage` na equipe                   | `Name`, `Team`                                      |
| `invite`                        | `manage_roles` no escopo             | `Email`, `Scope`, `Role`                            |
| `role.bind`                     | `manage_roles` no escopo             | `User`, `Scope`, `Role`                             |
| `role.remove`                   | `manage_roles` no escopo             | `User`, `Scope`                                     |
| `team.transfer`                 | `manage_roles` nas duas equipes      | `User`, `Scope`, `Team`, `Role`                     |
| `service.create`                | `manage_roles` no escopo             | `Name`, `Scope`, `Role`, `Permissions`, `ExpiresAt` |
| `service.revoke`                | O criador ou quem tem `manage_roles` | `ID`                                                |
| `recover`                       | Proprietário da instalação           | `User`                                              |
| `hybrid.status`                 | Proprietário da instalação           | Nenhuma                                             |
| `hybrid.replay`                 | Proprietário da instalação           | `ID`                                                |

Uma conta de serviço pode usar `identity.list` e `action.describe`, mas não as outras ações desta tabela.

## Chamar a API de gerenciamento diretamente {#api}

O console e a CLI usam a mesma API. Um programa pode chamá-la com HTTP e JSON:

```bash
curl https://gateway.example.org/delino.gateway.v1.ManagementService/Execute \
  -H "Authorization: Bearer $DELINO_GATEWAY_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{"action":"request.get","workspace":"<workspace-id>","inputJson":"{\"ID\":\"<request-id>\"}"}'
```

- `inputJson` é o objeto de entrada como uma string JSON. Uma mensagem pode ter até 16 MiB. Uma mensagem de `backup.restore` pode ter até 64 MiB se não estiver comprimida e vier de um chamador conectado.
- Uma resposta bem-sucedida contém `requestId` e `resultJson`. Decodifique `resultJson` como JSON.
- Um erro contém um código do [Connect](https://connectrpc.com/docs/protocol/#error-codes) em `code` e o código do gateway em `message`. O cabeçalho `X-Request-ID` contém o ID da solicitação.
- Se uma entrada estiver incorreta, os detalhes do erro conterão um texto, o `field` e, muitas vezes, um `hint`.

| `code`                | `message`                 | Significado                                                                                    |
| --------------------- | ------------------------- | ---------------------------------------------------------------------------------------------- |
| `invalid_argument`    | `invalid_input`           | Ação ou campo desconhecido, ou valor não permitido.                                            |
| `unauthenticated`     | `authentication_required` | O token está ausente, incorreto ou expirado.                                                   |
| `permission_denied`   | `permission_denied`       | A função não permite a ação ou o objeto pertence a outro escopo.                               |
| `already_exists`      | `conflict`                | O objeto já existe ou seu estado não permite a alteração.                                      |
| `failed_precondition` | `preview_required`        | A confirmação não corresponde ao estado atual.                                                 |
| `resource_exhausted`  | `request_too_large`       | A requisição ultrapassa o limite de tamanho. Nada foi alterado.                                |
| `resource_exhausted`  | `archive_too_large`       | `backup.create` não consegue retornar um arquivo que caiba nos limites de tamanho.             |
| `resource_exhausted`  | `rate_limited`            | Muitas tentativas de senha, convite ou recuperação. Aguarde o tempo indicado em `Retry-After`. |
| `not_found`           | `resource_unavailable`    | O objeto não existe.                                                                           |
| `unavailable`         | `provider_unavailable`    | Não foi possível ler a lista de modelos do provedor.                                           |
| `unavailable`         | `state_unavailable`       | O banco de dados não está disponível. É possível que a alteração tenha sido salva.             |
