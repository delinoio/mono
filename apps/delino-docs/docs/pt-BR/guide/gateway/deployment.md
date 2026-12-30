# Implantação

Esta página descreve a configuração de um servidor para uma equipe: TLS, rede, gerenciador de serviços, réplicas e monitoramento do processo. Primeiro, siga as etapas de [Instalação](/pt-BR/guide/gateway/installation).

## Requisitos

- Um banco de dados PostgreSQL de uso exclusivo do gateway. Se o banco de dados estiver em outro host, use TLS com verificação de certificado: adicione `sslmode=verify-full` a `DATABASE_URL`.
- Um proxy reverso ou um balanceador de carga que faça a terminação de TLS. O gateway em si atende apenas por HTTP.
- Um gerenciador de segredos para `MASTER_KEY`, a senha do banco de dados e os tokens das integrações.

## Configure o TLS na frente do gateway {#tls}

Por padrão, o gateway escuta em `127.0.0.1:8080`, o que permite que um proxy no mesmo host se conecte a ele. Se o proxy estiver em outro host, defina `ADDR`, por exemplo, como `:8080`, e permita apenas o acesso do proxy no firewall.

Publique apenas estes caminhos:

| Caminho                                 | Usuários                                                                                     |
| --------------------------------------- | -------------------------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Aplicações                                                                                   |
| `/`, `/console/`                        | Pessoas que usam o console                                                                   |
| `/delino.gateway.v1.ManagementService/` | O console, a CLI e as contas de serviço                                                      |
| `/status`                               | Qualquer pessoa, se você [publicar um status](/pt-BR/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | Agentes de IA. Um texto público fixo sem dados sobre a sua instalação                        |

Mantenha `/metrics`, `/livez` e `/readyz` privados. Eles não exigem autenticação.

Este exemplo usa o Caddy. Ele obtém um certificado e não publica os caminhos privados:

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configure o proxy com estas regras:

- Não armazene as respostas em buffer. Os fluxos de dados devem chegar ao cliente imediatamente. Permita conexões WebSocket se você usar o Realtime.
- Defina os tempos limite do proxy com valores superiores ao [tempo limite do gateway](/pt-BR/guide/gateway/inference-api#limits).
- Permita corpos de solicitação de até 64 MiB se suas aplicações enviarem arquivos ou imagens.
- Não registre nos logs os corpos das mensagens, as strings de consulta nem os cabeçalhos `Authorization`, `X-Api-Key` e `X-Goog-Api-Key`.
- Se precisar restringir as redes dos clientes, faça isso no proxy. As regras de IP para inferência usam o [endereço do proxy](/pt-BR/guide/gateway/policies#access).

Nas versões posteriores à 0.7.4, para login com senha, aceitação de convites e recuperação de senha, o gateway conta as tentativas por e-mail ou tíquete e por IP do cliente. Por padrão, o gateway não conta tentativas por IP em conexões de loopback. Se o proxy acessa o gateway por uma conexão que não é de loopback, como um proxy no host de uma instalação do Docker Compose, defina `TRUSTED_PROXY=true`. Caso contrário, todos os usuários do proxy compartilham o limite de tentativas para o IP dele. Permita que apenas o proxy confiável acesse o endereço de escuta do gateway. Configure o proxy para que a última entrada de `X-Forwarded-For` seja o IP verificado do cliente.

A API de gerenciamento e a API de inferência podem usar nomes de host ou redes diferentes. Por exemplo, publique os caminhos de inferência para suas aplicações e os demais caminhos apenas na rede do escritório.

O gateway precisa de acesso de saída via HTTPS aos provedores e aos armazenamentos de segredos, webhooks e provedor de identidade que você configurar. Ele também lê o [catálogo de modelos](/pt-BR/guide/gateway/providers#models) público de `https://models.dev`, a menos que você defina `MODELS_DEV_URL`.

## Execute o gateway como serviço

Este exemplo é uma unidade do systemd. Crie um usuário de sistema `delino-gateway` e grave as configurações em `/etc/delino-gateway/env` com as permissões `0600`, em linhas no formato `NAME=value`. Coloque os valores JSON entre aspas simples.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

Se usar contêineres, forneça as configurações por meio do recurso de gerenciamento de segredos da sua plataforma. O contêiner não precisa de volume.

## Pare o gateway {#stop}

Ao receber SIGTERM ou SIGINT, o gateway recusa novas conexões e dá às solicitações ativas 15 segundos para serem concluídas. Uma solicitação que ainda não chegou a um provedor recebe o status 503.

Após 15 segundos, o gateway cancela as solicitações restantes, registra-as como `uncertain` e encerra o processo com o status 1. [Liquide essas solicitações](/pt-BR/guide/gateway/usage#settle). Se todas as solicitações forem concluídas a tempo, o status de saída será 0.

Dê ao processo pelo menos 35 segundos antes que o gerenciador de serviços force seu encerramento:

- systemd: `TimeoutStopSec=45`.
- Docker: `docker stop -t 35 <container>`. O padrão de 10 segundos é insuficiente.
- Kubernetes: `terminationGracePeriodSeconds: 45`.

## Execute mais de um processo {#replicas}

Você pode executar vários processos do gateway com o mesmo banco de dados. Todos os processos compartilham os orçamentos, os limites de taxa de inferência, as sessões e a fila. Nas versões posteriores à 0.7.4, cada processo conta as tentativas relacionadas a senhas separadamente e zera os contadores ao reiniciar. Para cada e-mail ou tíquete e para cada IP de cliente, o processo aceita até dez tentativas no total, contando as falhas dos últimos 15 minutos e as tentativas em andamento. Quando o gateway recusa uma tentativa, ele retorna HTTP 429 com o cabeçalho `Retry-After`.

- Use a mesma versão, os mesmos valores de `DATABASE_URL` e `MASTER_KEY` e as mesmas configurações em todos os processos. Os armazenamentos de segredos e os webhooks são configurados por processo, portanto, uma divergência causa erros em apenas algumas solicitações.
- O balanceador de carga não precisa de afinidade de sessão.
- Colete as métricas de `/metrics` em cada processo.

Mais processos melhoram a disponibilidade. Eles não aumentam o número de operações de gravação por segundo, pois todos os processos gravam na mesma linha do banco de dados. Cada solicitação de inferência gera várias operações de gravação, e o tempo de cada operação aumenta conforme cresce a quantidade de solicitações, registros de uso e entradas de auditoria retidos. Se o gateway ficar lento, reduza os valores de [`REQUEST_TTL`, `USAGE_TTL` e `AUDIT_TTL`](/pt-BR/guide/gateway/settings) e faça testes com uma carga realista.

## Verifique a integridade do processo {#health}

| Endpoint      | Sucesso | Uso                                                                                                                                                            |
| ------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`  | 204     | O processo está em execução. Use este endpoint para decidir se deve reiniciá-lo.                                                                               |
| `GET /readyz` | 204     | O gateway consegue ler o banco de dados e, com o Hybrid, tem uma política válida. Use este endpoint no balanceador de carga. Em caso de falha, o status é 503. |

O estado dos provedores não altera esses resultados. [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring) descreve as métricas, os rastreamentos e os alertas.

## Lista de verificação para produção

1. `MASTER_KEY` está em um gerenciador de segredos, separada dos backups do banco de dados.
2. O banco de dados tem backups diários e você testou uma [restauração](/pt-BR/guide/gateway/backup-upgrade#disaster).
3. O TLS está ativo e `/metrics` não está acessível ao público.
4. O espaço de trabalho tem um [orçamento](/pt-BR/guide/gateway/policies#budgets) e cada chave virtual tem limites.
5. As [verificações de integridade](/pt-BR/guide/gateway/routing#health) estão ativadas para os provedores com lista de modelos. Na versão 0.7.1 e anteriores, você também definiu `Failures` para os demais provedores.
6. Sua equipe recebe [alertas](/pt-BR/guide/gateway/monitoring#alerts) de orçamento e de incidentes.
7. As aplicações não [tentam novamente](/pt-BR/guide/gateway/applications#retries) de forma automática as solicitações de resultado incerto.

## Remova o gateway {#removal}

1. Configure suas aplicações para usar outro endpoint e revogue as chaves virtuais.
2. Revogue as chaves de provedor em cada provedor.
3. Pare o gateway e remova o executável ou a imagem do contêiner.
4. Exclua o banco de dados e seus backups se não precisar mais dos registros de uso e de auditoria. Em seguida, exclua a chave de instalação.

## Próximas etapas

- [Backup e atualização](/pt-BR/guide/gateway/backup-upgrade)
- [Referência de configurações](/pt-BR/guide/gateway/settings)
