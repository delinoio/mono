# Referência de configurações

O servidor lê as configurações das variáveis de ambiente ao iniciar. Use os mesmos valores em todos os processos de uma instalação e reinicie os processos após uma alteração. As variáveis da ferramenta de linha de comando estão na [referência de comandos](/pt-BR/guide/gateway/cli).

As configurações de um espaço de trabalho, como aliases e orçamentos, não são variáveis de ambiente. Consulte [Configuração do espaço de trabalho](/pt-BR/guide/gateway/configuration).

## Servidor

| Variável                                       | Padrão                        | Significado                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| ---------------------------------------------- | ----------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `DATABASE_URL`                                 | Obrigatória                   | URL de conexão com o PostgreSQL. Para um servidor remoto, adicione `sslmode=verify-full`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `MASTER_KEY`                                   | Obrigatória                   | [Chave da instalação](/pt-BR/guide/gateway/installation#master-key): 32 bytes aleatórios em Base64.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `ADDR`                                         | `127.0.0.1:8080`              | Endereço de escuta. A imagem do contêiner define `:8080`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `TRUSTED_PROXY`                                | `false`                       | Usa o último endereço IP do último cabeçalho `X-Forwarded-For` para limitar as tentativas relacionadas a senhas. Defina como `true` apenas atrás de um [proxy confiável](/pt-BR/guide/gateway/deployment#tls). Requer uma versão posterior à 0.7.4.                                                                                                                                                                                                                                                                                                                                                                                             |
| `PUBLIC_ORIGIN`                                | Nenhum                        | Origem opcional que os clientes usam para acessar o gateway, por exemplo, `https://gateway.example.org`. Os links `polling_url`, `urls` e `unsigned_urls` nas respostas de [vídeos](/pt-BR/guide/gateway/inference-api#operations) gerenciados começam com essa origem. Por padrão, a variável não é definida, portanto os links são caminhos relativos à raiz, como `/api/v1/videos/<id>`. Use HTTPS. HTTP só é permitido para `localhost` ou um endereço de loopback. A origem não deve incluir informações de usuário, caminho, consulta nem fragmento. Se o valor for inválido, o servidor não inicia. Requer uma versão posterior à 0.7.2. |
| `REQUEST_TTL`                                  | `720h`                        | Retenção dos detalhes das solicitações e dos rastreamentos de execuções.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `USAGE_TTL`                                    | `8760h`                       | Retenção dos registros de uso, extratos e alertas de orçamento.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `AUDIT_TTL`                                    | `8760h`                       | Retenção do log de auditoria.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `IDEMPOTENCY_TTL`                              | `24h`                         | Retenção de uma chave [`Idempotency-Key`](/pt-BR/guide/gateway/inference-api#idempotency) após o término da solicitação.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`                | Desativado                    | [Login com OpenID Connect](/pt-BR/guide/gateway/access#oidc). Defina ambas as variáveis. O emissor deve usar HTTPS e estar disponível na inicialização.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `SECRET_STORES`                                | Nenhum                        | Array JSON de [armazenamentos de segredos](#secret-stores).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `WEBHOOKS`                                     | Nenhum                        | Array JSON de [destinos de webhooks](#webhooks).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `STOP_ATTEMPTS`                                | `1`                           | Tentativas de entrega da notificação de parada de uma [execução de agente](/pt-BR/guide/gateway/agent-runs#stop), de 1 a 20.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `OPENAI_BILLING`                               | Nenhum                        | Array JSON para a [importação dos custos da OpenAI](/pt-BR/guide/gateway/usage#openai-billing).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `MODELS_DEV_URL`                               | `https://models.dev/api.json` | Origem do [catálogo de modelos](/pt-BR/guide/gateway/providers#models) diário. Defina a URL HTTPS de um espelho ou `off` para interromper o download.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `HYBRID`, `HYBRID_TOKEN`, `HYBRID_SIGNING_KEY` | Desativada                    | Conexão com o [Gateway Cloud](/pt-BR/guide/gateway/cloud#hybrid). Defina as três variáveis.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |

Os valores de retenção são durações do Go com as unidades `h`, `m` e `s`, como `720h`. Dias não são uma unidade válida. O gateway mantém as solicitações ativas e as não liquidadas por mais tempo do que esses prazos.

`bootstrap` usa apenas `DATABASE_URL` e `MASTER_KEY`.

## Telemetria {#telemetry}

| Variável                             | Significado                                                       |
| ------------------------------------ | ----------------------------------------------------------------- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | URL base de um coletor OTLP/HTTP.                                 |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | URL completa para rastreamentos. Tem prioridade sobre a URL base. |

O gateway exporta apenas rastreamentos e somente se uma dessas variáveis estiver definida. A URL não pode conter nome de usuário, string de consulta nem fragmento. Para obter métricas, colete os dados de [`/metrics`](/pt-BR/guide/gateway/monitoring#metrics).

## Armazenamentos de segredos {#secret-stores}

`SECRET_STORES` registra os segredos que o gateway pode ler ou gravar. A API de gerenciamento aceita apenas o nome de uma entrada, nunca um endereço ou caminho.

```json
[
  {
    "Workspace": "<workspace-id>",
    "Ref": "team-inference",
    "Purpose": "provider",
    "Origin": "https://api.openai.com",
    "Backend": "vault",
    "Endpoint": "https://vault.example.org",
    "Mount": "kv",
    "Secret": "team/inference",
    "Field": "value",
    "TokenEnv": "VAULT_TOKEN_INFERENCE"
  }
]
```

| Campo       | Significado                                                                                                                                                                                                    |
| ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Workspace` | ID do espaço de trabalho que pode usar a entrada.                                                                                                                                                              |
| `Ref`       | Nome da entrada. É exclusivo no espaço de trabalho.                                                                                                                                                            |
| `Purpose`   | `provider`: o gateway lê uma [chave de provedor](/pt-BR/guide/gateway/providers#secret-reference). `delivery`: o gateway grava uma [chave virtual após a rotação](/pt-BR/guide/gateway/virtual-keys#schedule). |
| `Origin`    | Obrigatório para `provider`: a origem do provedor que pode receber a chave, como `https://api.openai.com`. Consulte [Origens aprovadas](#secret-origin).                                                       |
| `Backend`   | `vault`, `infisical`, `aws`, `google` ou `azure`.                                                                                                                                                              |
| `Secret`    | Nome ou caminho do segredo no armazenamento.                                                                                                                                                                   |
| `TokenEnv`  | Nome da variável de ambiente que contém o token do armazenamento. É opcional apenas para `aws`, em que o token é o de sessão.                                                                                  |

| Backend     | Campos adicionais                                                                                                            |
| ----------- | ---------------------------------------------------------------------------------------------------------------------------- |
| `vault`     | `Endpoint` (origem HTTPS), `Mount` de um mecanismo KV versão 2 e `Field`. Uma gravação substitui todo o conteúdo do caminho. |
| `infisical` | `Endpoint` (origem HTTPS), `Project`, `Environment` e, opcionalmente, `Path`, que começa com `/`.                            |
| `aws`       | `Region` e os nomes de variáveis `AccessKeyEnv` e `SecretKeyEnv`.                                                            |
| `google`    | `Project`.                                                                                                                   |
| `azure`     | `Vault`, o nome do Key Vault.                                                                                                |

- O gateway usa o token como está e não o renova. Se o token tiver validade curta, outro processo deverá fornecer um novo token e reiniciar o gateway.
- Use uma identidade com permissão apenas de leitura para `provider` e outra com permissão apenas de gravação para `delivery`.
- Uma única entrada incorreta torna todas as entradas inutilizáveis. O servidor ainda inicia, mas toda tentativa de usar uma referência falha.

### Origens aprovadas {#secret-origin}

Uma entrada `provider` indica a única origem de provedor que pode receber a sua chave. Defina `Origin` com o esquema, o host e a porta, se houver, da URL base do provedor, sem caminho. Para a URL base `https://api.openai.com/v1`, a origem é `https://api.openai.com`. Informe a porta somente se a URL base a incluir. HTTP sem criptografia é válido apenas para `localhost` ou um endereço de loopback.

Você só pode usar a referência para um provedor nessa origem. O gateway verifica a origem quando você salva a chave e novamente antes de ler o armazenamento. Uma entrada `delivery` não usa `Origin`.

Se você atualizar de uma versão sem `Origin`, adicione o campo a cada entrada `provider` e reinicie o gateway. Até lá, o gateway não lê o segredo. Não é necessário salvar a chave novamente.

## Destinos de webhooks {#webhooks}

`WEBHOOKS` registra os destinos dos [alertas](/pt-BR/guide/gateway/monitoring#alerts) e das notificações de parada das [execuções de agentes](/pt-BR/guide/gateway/agent-runs).

```json
[
  {
    "Workspace": "<workspace-id>",
    "Name": "ops",
    "URL": "https://hooks.example.org/gateway",
    "Secret": "<at-least-32-characters>"
  }
]
```

- `URL` deve usar HTTPS. O valor de `Name` é exclusivo no espaço de trabalho.
- `Secret` é usado para assinar os eventos. Deve ter pelo menos 32 bytes. Crie-o com `openssl rand -hex 32`.
- Essa variável contém segredos, portanto forneça seu valor por meio de um gerenciador de segredos.

Um valor incorreto não impede a inicialização do servidor. O erro aparece quando você salva uma regra de alerta que usa o destino.

## Configurações incorretas

Se uma configuração estiver incorreta, `serve` encerra a execução com a mensagem `gateway failed. Check the installation settings, database and listener`. A mensagem não diz qual configuração está errada. [Solução de problemas](/pt-BR/guide/gateway/troubleshooting#start) mostra como encontrá-la.
