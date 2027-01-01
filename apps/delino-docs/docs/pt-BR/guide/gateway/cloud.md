# Gateway Cloud

O Gateway Cloud é uma versão prévia hospedada do Delino Gateway. Ele tem dois modos:

- **Inferência hospedada:** a Delino executa o gateway. Seus aplicativos enviam solicitações para `https://gateway.api.delino.io`, e você fornece suas próprias chaves de provedor.
- **Hybrid:** sua própria instalação processa as solicitações. Você publica a política dela no Gateway Cloud, que recebe o status e o uso total.

Você paga diretamente aos provedores de modelos. Na inferência hospedada, o Gateway Cloud também cobra 0,1 crédito por solicitação de modelo bem-sucedida. Por isso, [vincule uma conta de faturamento](/pt-BR/guide/accounts-billing#set-up-billing) antes de enviar solicitações a um provedor. Solicitações simuladas e o Hybrid não são cobrados.

Você precisa de uma [conta Delino](/pt-BR/guide/accounts-billing/account).

## Usar o console web {#console}

1. Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente. Abra o [Gateway Cloud](https://console.delino.io/products/gateway), que mostra a **Visão geral** da sua organização pessoal. Para trabalhar em equipe, selecione primeiro a organização da equipe no Delino Console e abra o Gateway Cloud nela. Abrir o Gateway Cloud não cria nenhum espaço de trabalho; por isso, primeiro um administrador do Gateway cria uma equipe em **Acesso**, o que já cria o espaço de trabalho `Default` dela.
2. Adicione um provedor, uma chave de provedor e um alias. As páginas são as mesmas do console da sua própria instalação, exceto pelos recursos que [não estão disponíveis no Gateway Cloud](#differences).
3. Emita uma chave virtual. A página **Visão geral** mostra a URL base para os SDKs.
4. Para usar várias das suas próprias assinaturas, abra **Contas**. **Modelos** mostra as grandes alterações de preço que aguardam sua decisão.

Na página **Instalações**, você registra e gerencia as instalações do [Hybrid](#hybrid).

O console ainda não tem as páginas **Integridade** e **Configuração** e não pode criar tokens de serviço. Para alertas, o log de auditoria, as [configurações do espaço de trabalho](/pt-BR/guide/gateway/configuration) e os [tokens de serviço](#service-tokens), use a ferramenta de linha de comando.

As próximas seções descrevem como realizar as mesmas tarefas pela linha de comando.

## Preparar a linha de comando {#before-you-start}

- [Instale o pacote ou a imagem](/pt-BR/guide/gateway/installation) do `delino-gateway` na versão 0.7.0 ou posterior.
- Solicite ao administrador que concedeu seu acesso o endpoint de login e o ID do aplicativo para a prévia. O comando não tem valores padrão para esses parâmetros.
- Instale o `jq`. Os exemplos são para Bash.

## Entrar pela linha de comando {#sign-in}

1. Defina os valores de login e o ID da organização para o Gateway Cloud.

   ```bash
   export DELINO_GATEWAY_LOGTO_ENDPOINT=<sign-in-endpoint>
   export DELINO_GATEWAY_CLOUD_ORGANIZATION_ID=<organization-id>
   export DELINO_GATEWAY_LOGTO_APP_ID=<application-id>
   ```

2. Inicie o login. O comando mostra um endereço web e um código. Abra o endereço, entre na sua conta e insira o código.

   ```bash
   delino-gateway cloud login --save
   delino-gateway cloud whoami
   ```

O comando [salva o login](/pt-BR/guide/gateway/cli#saved-login) e seu primeiro espaço de trabalho para os próximos comandos `cloud`. Ele renova o token de acesso automaticamente. Para revogar e excluir o login, execute `delino-gateway cloud logout`.

As versões posteriores à 0.7.4 não conseguem renovar um login que uma versão anterior salvou no chaveiro do sistema operacional. Depois de atualizar, execute `delino-gateway cloud login --save` novamente.

Para manter o token apenas no terminal atual, use este comando:

```bash
export DELINO_GATEWAY_CLOUD_TOKEN="$(delino-gateway cloud login)"
```

Esse token é válido por pouco tempo. Quando um comando retornar `unauthenticated`, entre novamente. Ao terminar, execute `unset DELINO_GATEWAY_CLOUD_TOKEN`.

## Usar a inferência hospedada {#hosted}

1. Obtenha o ID do espaço de trabalho criado no Gateway Cloud.

   ```bash
   workspace="$(delino-gateway cloud rpc identity.list --json | jq -er '.Workspaces[0].ID')"
   ```

2. Adicione um provedor simulado e um alias:

   ```bash
   printf '%s\n' '{"Name":"demo","Mock":true}' |
     delino-gateway cloud rpc provider.set --workspace "$workspace" --input -
   printf '%s\n' '{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1","Context":8192,"Free":true}]}' |
     delino-gateway cloud rpc alias.set --workspace "$workspace" --input -
   ```

3. Emita uma chave virtual e envie uma solicitação:

   ```bash
   virtual_key="$(printf '%s\n' '{"Name":"test"}' |
     delino-gateway cloud rpc key.issue --workspace "$workspace" --input - --json | jq -er '.Token')"
   curl https://gateway.api.delino.io/v1/chat/completions \
     -H "Authorization: Bearer $virtual_key" \
     -H 'Content-Type: application/json' \
     -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
   ```

Para usar um provedor real, siga as instruções de [Provedores e chaves](/pt-BR/guide/gateway/providers) com `cloud rpc` e `--workspace`. Defina os [limites](/pt-BR/guide/gateway/policies) antes de emitir chaves. Nos aplicativos, use a URL base `https://gateway.api.delino.io/v1` para os SDKs da OpenAI e `https://gateway.api.delino.io` para os SDKs da Anthropic e do Google.

Estes comandos também funcionam com o Gateway Cloud:

- `delino-gateway account connect <service> --name <name> --pool <pool> --cloud` conecta [suas próprias assinaturas](/pt-BR/guide/gateway/account-pools).
- `delino-gateway setup <client> --model <alias> --issue-key --cloud` configura o [Claude Code, o Codex ou o OpenCode](/pt-BR/guide/gateway/applications#coding-agents).
- `delino mcp install <client> --cloud` permite que um [agente de IA](/pt-BR/guide/gateway/ai-agents) opere o seu espaço de trabalho.

A CLI não usa `DELINO_GATEWAY_WORKSPACE`, `DELINO_GATEWAY_TOKEN` nem `DELINO_GATEWAY_URL` nos comandos `cloud`. Especifique o espaço de trabalho com `--workspace` ou use o espaço de trabalho do login salvo.

### Diferenças em relação à sua própria instalação {#differences}

- Um provedor real deve exigir uma chave, e sua URL base deve ter uma origem HTTPS aprovada pela Delino. Para outras origens, `provider.set` falha com `permission_denied`. Por padrão, as origens de todas as predefinições com uma URL base pública estão aprovadas. Não é possível usar um provedor na sua própria rede.
- Forneça a chave do provedor em `Secret`. Não é possível usar referências a armazenamentos de segredos.
- Você pode criar equipes, espaços de trabalho e [tokens de serviço](#service-tokens). O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.
- Os seguintes recursos não estão disponíveis: backup e restauração, execuções de agentes, rotação programada de chaves, webhooks, status público, extratos de provedores e login via OIDC.
- Você pode alterar toda a [configuração do espaço de trabalho](/pt-BR/guide/gateway/configuration) com `config.preview`, `config.apply`, `config.history` e `config.rollback`. Cada provedor dessa configuração deve ser simulado ou usar uma origem aprovada e exigir uma chave. O comando `config.import` remove os demais endpoints e emite um aviso.
- O valor de `Health.ProbeInterval` deve ser 0 ou, no mínimo, um minuto. Sem verificações de integridade, um [modelo não íntegro](/pt-BR/guide/gateway/routing#health) só se recupera por meio de uma solicitação posterior.
- Uma [regra de acesso](/pt-BR/guide/gateway/policies#access) `CIDRs` compara o endereço IP do seu cliente.
- Uma regra de monitoramento não pode ter um `Destination`. Consulte os [alertas registrados](/pt-BR/guide/gateway/monitoring#recorded-alerts) com `monitor.get` e a integridade dos provedores com `status.get`.

Os detalhes das solicitações são mantidos por 30 dias. Os registros de uso e as entradas de auditoria são mantidos por 365 dias.

### Conceder acesso próprio a um programa {#service-tokens}

O token de `cloud login` é válido por pouco tempo. Para um agente de IA ou outro programa, crie um token de serviço para um único espaço de trabalho. Inclua apenas as permissões de que o programa precisa. O token deste exemplo é válido por 30 dias:

```bash
expires="$(date -u -d '+30 days' +%Y-%m-%dT%H:%M:%SZ)"
jq -n --arg scope "$workspace" --arg expires "$expires" \
  '{Name:"agent",Scope:$scope,Role:"admin",Permissions:["view","use","manage"],ExpiresAt:$expires}' |
  delino-gateway cloud rpc service.create --input - --json > service.json
```

No macOS, use `date -u -v+30d +%Y-%m-%dT%H:%M:%SZ` na primeira linha.

O arquivo `service.json` contém o token. Transfira o valor de `Token` para o gerenciador de segredos do programa com o nome `DELINO_GATEWAY_CLOUD_TOKEN` e exclua o arquivo.

- Se o programa tiver sua própria conta de usuário em um computador, ele poderá, como alternativa, [salvar o token](/pt-BR/guide/gateway/cli#saved-login) com `delino-gateway cloud login --token --save`.
- `Scope` é o ID de uma equipe ou de um espaço de trabalho. O campo `ExpiresAt` é opcional e pode indicar uma data de até 365 dias no futuro.
- `Permissions` pode conter `view`, `use`, `manage` e `manage_keys`. Um programa que conecta contas ou altera pools precisa de `manage_keys`. Para verificar uma nova conta e mostrar o status dela, ele também precisa de `view`. Para emitir uma chave virtual, ele precisa de `manage` e `use`.
- O token funciona com `cloud rpc` e com os comandos `account`, `setup` e `delino mcp` com a opção `--cloud`. Ele não permite executar inferências, alterar instalações do Hybrid nem criar equipes, espaços de trabalho ou outros tokens de serviço.
- `identity.list` mostra as contas de serviço ativas em `Services`. Para revogar uma delas, use `service.revoke` com o respectivo `ID`. As chaves virtuais que a conta emitiu para si mesma deixam de funcionar ao mesmo tempo.

## Gerenciar sua instalação com o Hybrid {#hybrid}

Com o Hybrid, sua instalação continua processando todas as solicitações e mantendo as chaves dos provedores. Ela inicia a conexão com o Gateway Cloud, portanto, você não precisa permitir conexões de entrada.

### Conectar uma instalação

1. Configure os provedores, as chaves dos provedores e as rotas na sua instalação. Mantenha a [sessão de gerenciamento local](/pt-BR/guide/gateway/cli#session) em `DELINO_GATEWAY_TOKEN` e `DELINO_GATEWAY_WORKSPACE` e o token da nuvem em `DELINO_GATEWAY_CLOUD_TOKEN`.
2. Registre a instalação. O nome serve para as pessoas a identificarem e pode ter até 128 bytes. Cada uma das suas instalações precisa de um nome próprio até que você a revogue. O Gateway Cloud também limita o número de instalações de cada conta, incluindo as revogadas.

   ```bash
   registration="$(delino-gateway cloud register edge --json)"
   installation="$(printf '%s\n' "$registration" | jq -er '.credentials.installationId')"
   ```

3. Publique a configuração atual como a primeira versão. O documento é um objeto JSON com uma entrada para cada espaço de trabalho. Na primeira publicação, a versão esperada é 0.

   ```bash
   delino-gateway rpc config.get --json |
     jq --arg id "$DELINO_GATEWAY_WORKSPACE" '{($id): .}' > policy.json
   delino-gateway cloud publish "$installation" 0 --input policy.json
   ```

   Se a instalação tiver mais de um espaço de trabalho configurado, inclua todos no mesmo objeto. Antes de publicar, verifique se os nomes, as URLs e as respostas simuladas não contêm segredos nem dados de clientes.

4. Transfira dois valores de `registration` para o gerenciador de segredos da instalação: `.credentials.token` como `HYBRID_TOKEN` e `.credentials.signingKey` como `HYBRID_SIGNING_KEY`. O Gateway Cloud não os mostrará novamente. Em seguida, execute `unset registration`.
5. Defina `HYBRID` em todos os processos da instalação e reinicie a instalação. O valor de `Validity` é expresso em nanossegundos: neste exemplo, corresponde a cinco minutos.

   ```json
   {
     "Endpoint": "https://gateway.api.delino.io",
     "InstallationID": "<installation-id>",
     "Validity": 300000000000,
     "MaxAttempts": 8
   }
   ```

6. Verifique a conexão. O valor de `Serving` deve ser `true`.

   ```bash
   delino-gateway rpc hybrid.status
   ```

   O console mostra os mesmos dados em **Acesso**, na aba **Hybrid**. Somente o proprietário da instalação pode vê-los.

### Alterar a política

1. Consulte a versão e a política atuais:

   ```bash
   delino-gateway cloud get "$installation" --json |
     jq '{version: .installation.version, policy: (.configurationJson | fromjson)}'
   ```

2. Edite a política completa e publique-a com o número da versão atual:

   ```bash
   delino-gateway cloud publish "$installation" <current-version> --input policy.json
   ```

A instalação verifica a nova versão em poucos segundos e a aplica. Se outra pessoa tiver feito uma publicação nesse intervalo, o comando falhará com `failed_precondition`. Consulte a política novamente.

Enquanto o Hybrid estiver ativo, a instalação recusará alterações locais nos provedores, nos aliases, nas políticas e na configuração, além de operações de restauração. As chaves de provedor, as chaves virtuais e as funções permanecem locais, e você pode alterá-las.

O Gateway Cloud não pode adicionar nem alterar provedores. Os provedores da política publicada devem ser os mesmos da instalação. Para alterar um provedor:

1. Remova as três configurações de `HYBRID` da instalação e reinicie-a.
2. Altere o provedor localmente.
3. Publique a nova configuração.
4. Restaure as configurações e reinicie a instalação novamente.

### Perda de conexão

Cada sincronização bem-sucedida prorroga a validade da política por cinco minutos ou pelo período definido em `Validity`, se for menor. Se a conexão cair, a instalação continuará usando a última política até o fim desse prazo. Depois disso, recusará todas as solicitações com o status 403, e `GET /readyz` retornará 503. A instalação voltará a aceitar solicitações quando uma sincronização for bem-sucedida.

### Consultar o status e o uso

```bash
delino-gateway cloud list
delino-gateway cloud get "$installation" --json
```

O resultado contém o último status informado, o horário do informe em `reportedUnix` e o uso por hora, por um período máximo de 168 horas. O status pode estar desatualizado, portanto, verifique o horário. Para consultar o uso anterior a esse período, adicione a hora mais antiga retornada, em segundos Unix, após o ID da instalação.

Se a entrega de um relatório falhar várias vezes, a instalação o reterá. Corrija o problema e use **Reenviar entrega por ID** na aba **Hybrid** ou `hybrid.replay` com o `ID` de `HeldIDs`.

### O que o Gateway Cloud recebe {#hybrid-data}

- A configuração publicada.
- O status: versão da política, última sincronização, expiração, estado de atendimento das solicitações, falha de sincronização e número de relatórios retidos.
- O uso de toda a instalação por hora: solicitações, tokens de entrada, tokens de saída e custo. Nas versões posteriores à 0.7.4, a instalação envia o uso de uma hora pelo menos cinco minutos depois que ela termina.

O Gateway Cloud não recebe prompts, respostas, chaves de provedor, chaves virtuais nem dados de uso por chave ou cliente individual.

### Rotacionar as credenciais ou revogar a conexão

- `delino-gateway cloud rotate "$installation" --json` substitui o token e a chave de assinatura. Os valores antigos deixam de funcionar imediatamente, portanto, configure os novos valores em todos os processos antes que a política atual expire.
- `delino-gateway cloud revoke "$installation"` encerra o registro permanentemente. A instalação pode continuar usando a última política por até cinco minutos. Para usar a instalação sem o Gateway Cloud, remova as configurações de `HYBRID` e reinicie a instalação. Ela mantém a última política como configuração local.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/gateway/security) compara o que cada modo armazena.
- [Referência de comandos](/pt-BR/guide/gateway/cli) lista os comandos da nuvem.
