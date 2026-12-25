# Solução de problemas

Localize a mensagem, o status ou o código que você vê. Cada entrada apresenta a causa e a solução.

Duas ferramentas respondem à maioria das dúvidas sobre uma solicitação recusada:

- O cabeçalho `X-Delino-Gateway-Code` da resposta identifica o erro. A [API de inferência](/pt-BR/guide/gateway/inference-api#errors) lista todos os códigos.
- Uma [simulação](/pt-BR/guide/gateway/routing#simulate) mostra por que cada rota foi recusada.

## O gateway não inicia {#start}

`serve` exibe a mesma mensagem para todos os problemas: `gateway failed. Check the installation settings, database and listener`. Verifique estas causas na ordem indicada:

1. **Banco de dados:** conecte-se com `psql "$DATABASE_URL"` a partir do mesmo host ou contêiner. A função do banco de dados deve ter permissão para criar uma tabela. Em um contêiner, `127.0.0.1` não é o host.
2. **Chave de instalação:** este comando deve exibir `32`:

   ```sh
   printf '%s' "$MASTER_KEY" | openssl base64 -d -A | wc -c
   ```

   A chave também deve ser a mesma que criou o conteúdo do banco de dados. Outra chave gera a mesma mensagem.

3. **Endereço de escuta:** outro processo pode estar usando a porta de `ADDR`.
4. **Valores de retenção:** `REQUEST_TTL`, `USAGE_TTL`, `AUDIT_TTL` e `IDEMPOTENCY_TTL` devem ser positivos, com as unidades `h`, `m` ou `s`. `30d` não é válido.
5. **Configurações opcionais:** remova `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `HYBRID`, `OPENAI_BILLING`, `STOP_ATTEMPTS` e os endpoints OTLP e adicione-os novamente um de cada vez. O emissor OIDC deve responder quando o gateway iniciar.

| Mensagem                                                                                                 | Causa e solução                                                                                                                         |
| -------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `incompatible installation state. Use a new database for Delino Gateway`                                 | O banco de dados pertence a outro produto mais antigo. Use um banco de dados vazio.                                                     |
| `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login` | As configurações estão incorretas, a senha tem menos de 12 bytes, o endereço de e-mail é inválido ou já existe um proprietário.         |
| `This Gateway build includes the API and CLI only.`                                                      | O executável foi compilado sem o console. Use uma versão oficial ou [compile-o com o console](/pt-BR/guide/gateway/installation#build). |

`GET /readyz` retorna 503 se o gateway não conseguir ler o banco de dados. Com o [modo híbrido](/pt-BR/guide/gateway/cloud#hybrid), também retorna 503 se não houver uma política válida.

## Erros da CLI

| Mensagem                                                                      | Causa e solução                                                                                                                                                                                                          |
| ----------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `gateway connection failed. Check the URL and action outcome before retrying` | O endereço está incorreto, o servidor não está em execução ou a chamada levou mais de dois minutos. Antes de repetir uma alteração, verifique se ela foi salva.                                                          |
| `use HTTPS or a local HTTP URL with a loopback IP address`                    | Use `http://127.0.0.1:8080` em vez de `http://localhost:8080`. Para outro host, use HTTPS.                                                                                                                               |
| `pipe a password or set DELINO_GATEWAY_PASSWORD to avoid terminal echo`       | O comando não solicita uma senha. [Forneça-a por meio de um pipe](/pt-BR/guide/gateway/cli#session).                                                                                                                     |
| `sign in again or check the service account token`                            | A sessão expirou após 12 horas, `DELINO_GATEWAY_TOKEN` está vazio ou o token foi revogado.                                                                                                                               |
| `access denied. Check the workspace and role grants`                          | Sua [função](/pt-BR/guide/gateway/access#roles) não permite a ação ou `DELINO_GATEWAY_WORKSPACE` está ausente ou incorreto. Enquanto o modo híbrido estiver ativo, alterações locais na política também serão recusadas. |
| `check the action name and input fields`                                      | A ação não existe, o nome ou o valor de um campo está incorreto ou o JSON faz referência a um objeto que não existe. Os nomes dos campos começam com letra maiúscula.                                                    |
| `refresh the current state before submitting changes`                         | O objeto já existe ou a configuração mudou após a prévia. Consulte o estado atual e tente novamente.                                                                                                                     |
| `input must be one JSON object`                                               | A entrada está vazia, não está em formato JSON ou é uma lista.                                                                                                                                                           |

`invalid_argument` não identifica o campo incorreto. Estas são as causas frequentes:

- `provider.set`: a URL base usa HTTP para um host que não é local ou contém uma string de consulta. Outra possibilidade é que o provedor tenha uma chave e você tenha alterado a URL base.
- `provider.delete`: uma rota ou uma chave de provedor ainda usa o provedor.
- `alias.set`: o provedor não existe, o provedor exige uma chave e a rota não tem nenhuma, a chave pertence a outro provedor ou o alias combina rotas simuladas e reais. Duas rotas com o mesmo provedor, chave, modelo e versão também são recusadas.
- `policy.set`: uma janela não tem `TimeZone` ou `Reset` não está no formato `HH:MM`. Outra possibilidade é que `Priorities` contenha uma classe que a fila não define.
- `monitor.configure`: o destino não está em `WEBHOOKS` para este espaço de trabalho.
- `config.preview`: o documento contém um campo com o nome de um segredo, como `api_key`, ou um campo desconhecido.

## Um aplicativo recebe um erro

### 400 `invalid_request`

O gateway reconhece os campos de cada API e recusa os demais. Remova os campos e parâmetros de consulta que não fazem parte da API nativa. Duas causas frequentes são uma solicitação sem `model` em um espaço de trabalho sem alias padrão e os métodos `client.beta` do [SDK da Anthropic](/pt-BR/guide/gateway/applications).

### 401 `authentication`

- A chave virtual está incorreta, expirou ou foi revogada. Os tokens emitidos começam com `dgv_` ou `dge_`.
- O aplicativo envia duas credenciais, por exemplo, `Authorization` e `X-Api-Key`.
- Uma chave efêmera de uma execução exige o cabeçalho `X-Delino-Gateway-Run`. Uma execução interrompida não aceita solicitações.
- Um token de gerenciamento (`dgs_` ou `dgsa_`) não funciona para inferência.

### 401 ou 403 `upstream_failure`

O provedor recusou a chave do provedor ou a solicitação, e nenhuma outra rota pôde atendê-la. Verifique a chave junto ao provedor e [salve o novo segredo](/pt-BR/guide/gateway/providers#rotate). `credential.list` mostra se a chave está [bloqueada](/pt-BR/guide/gateway/routing#blocked-keys).

### `credential_exhausted`

A conta no provedor não tem saldo, cota ou assinatura. Isso não está relacionado a um orçamento do gateway. Regularize a conta no provedor e salve a chave do provedor novamente com o mesmo nome. O gateway voltará a usá-la imediatamente.

### 402 `budget_exhausted`

Um orçamento ou um limite vitalício foi esgotado. Use `policy.get` com a chave e consulte **Alertas de orçamento** em **Integridade**. Solicitações com resultado incerto mantêm parte do orçamento reservada: [faça o acerto dessas solicitações](/pt-BR/guide/gateway/usage#settle). Aumente o limite ou aguarde o próximo período.

### 403 `permission_denied`

- O proprietário da chave virtual não tem mais a permissão `use` no espaço de trabalho.
- Uma regra de conteúdo ou de ferramentas bloqueou a solicitação. Os `Events` da solicitação mostram a regra.
- A política da chave não tem um `TrustedCustomer` para o cabeçalho do cliente ou não permite a classe de prioridade.
- No modo híbrido, a política expirou.

### 422 `no_eligible_route` {#denied}

O alias não existe ou nenhuma rota pode atender à solicitação. Simule a solicitação e procure os motivos em `Denied`:

| Motivo                                                | Solução                                                                                                                                           |
| ----------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| Nenhuma entrada em `Denied`                           | O nome do alias está incorreto ou a solicitação não especifica um modelo e não há um alias padrão.                                                |
| `unsupported:/v1/...`                                 | Adicione o caminho a `Operations` do provedor.                                                                                                    |
| `unsupported:streaming`, `unsupported:tools` e outros | Adicione o recurso a `Features` da rota, se o modelo for compatível com ele.                                                                      |
| `context_limit`                                       | Defina `Context` da rota. Se já estiver definido, a entrada e a saída máxima são grandes demais.                                                  |
| `model_denied`, `provider_denied`                     | A política ou a chave virtual não permite a rota. `Models` deve conter o ID do modelo do provedor, não o alias.                                   |
| `region_denied`, `retention_denied`, `local_only`     | As regras de acesso não são compatíveis com `Region`, `RetentionDays` ou o provedor.                                                              |
| `ip_denied`                                           | O endereço do cliente não está em `CIDRs`. Quando há um proxy, esse é o endereço do proxy.                                                        |
| `credential_grant_denied`                             | A chave do provedor está restrita a outros usuários, chaves virtuais ou modelos.                                                                  |
| `credential_unavailable`                              | A chave do provedor está ausente ou o armazenamento de segredos não respondeu nos últimos 30 segundos.                                            |
| `key_unavailable`                                     | A chave do provedor está [bloqueada](/pt-BR/guide/gateway/routing#blocked-keys). `Block` em `credential.list` mostra a causa e o fim do bloqueio. |
| `quota_exhausted`                                     | O provedor informou que a cota foi esgotada. Aguarde o horário de redefinição indicado em **Chaves de provedor**.                                 |
| `provider_unhealthy`                                  | O modelo falhou várias vezes consecutivas. É necessária uma [verificação de integridade](/pt-BR/guide/gateway/routing#health) bem-sucedida.       |
| `stale_model`                                         | A última sincronização da lista de modelos falhou ou o modelo não está mais nela. [Sincronize](/pt-BR/guide/gateway/providers#models) novamente.  |
| `retired_model`                                       | A data de desativação já passou. Vincule outro modelo.                                                                                            |

Se a simulação encontrar uma rota, mas `Denial` contiver um texto como `budget exhausted` ou `rate limit reached`, um limite está impedindo a solicitação.

### 429

`rate_limit` vem do limite de `RPM` ou `TPM` do gateway ou do provedor. Se vier do provedor, o registro de solicitações mostrará uma tentativa com status 429. Para `capacity`, aumente `Concurrency` ou ative a [fila](/pt-BR/guide/gateway/policies#queue). Para `queue_full` e `queue_expired`, aumente a simultaneidade ou os limites da fila.

### 502 `uncertain` e 504 `timeout`

O provedor pode ter realizado o trabalho. Consulte o uso registrado pelo provedor antes de enviar a solicitação novamente e [faça o acerto da solicitação](/pt-BR/guide/gateway/usage#settle).

Se as respostas longas sempre terminarem após 120 segundos, aumente `TimeoutSeconds` no [espaço de trabalho](/pt-BR/guide/gateway/configuration#settings) e também em cada rota do alias.

### 503 `price_unknown`

A rota não tem preço de entrada ou de saída, ou a solicitação contém um arquivo cujo custo não pode ser estimado. Defina os preços na rota ou no catálogo de modelos.

### 503 `verification_failed`

O gateway não consegue usar o banco de dados ou está sendo encerrado. Verifique `GET /readyz`.

## O console

| Problema                                                     | Causa e solução                                                                                                                                                                                                                                  |
| ------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| A página de login abre novamente após recarregar             | A sessão expirou ou o navegador bloqueia cookies ou o armazenamento da guia. Cada guia do navegador tem sua própria sessão. Após um convite, uma redefinição de senha ou um login via OIDC, recarregar a página sempre encerra a sessão na guia. |
| `No workspace selected.`                                     | Você não tem nenhuma função que inclua um espaço de trabalho. Peça a um administrador que atribua uma função a você.                                                                                                                             |
| `Stale data. Refresh to check for changes.`                  | A página está desatualizada há mais de um minuto. Selecione **Atualizar**.                                                                                                                                                                       |
| Um botão que aparece para outra pessoa não aparece para você | Sua função não tem a permissão necessária.                                                                                                                                                                                                       |
| **Uso** está vazio após um teste                             | As solicitações simuladas não são registradas no uso. Consulte **Solicitações**.                                                                                                                                                                 |
| `That provider already exists. Choose a new name.`           | O console não substitui um provedor. Use [`provider.set`](/pt-BR/guide/gateway/providers) na CLI.                                                                                                                                                |

## Os alertas não chegam

1. Abra **Integridade** e, em seguida, **Regras de alerta e webhooks**. Uma entrega retida esgotou todas as tentativas. Corrija o receptor e tente entregar o evento novamente.
2. Se não houver nenhuma entrega, a condição não ocorreu ou a regra entrou em vigor depois que a condição ocorreu. Uma regra de orçamento envia um evento para cada período orçamentário.
3. Verifique se `WEBHOOKS` tem o mesmo valor em todos os processos.
4. O receptor deve responder com um status de 200 a 299 em até 10 segundos.

## Obtenha ajuda

[Abra uma issue no GitHub](https://github.com/delinoio/mono/issues/new). Inclua a versão, os IDs das solicitações, o resultado esperado, o resultado obtido e um pequeno exemplo com dados fictícios. Não inclua tokens, prompts, chaves de provedor nem uma configuração completa.
