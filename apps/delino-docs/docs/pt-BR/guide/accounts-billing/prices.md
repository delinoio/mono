# Preços e uso

O OwnSand cobra por quatro tipos de uso. Esta página lista os preços, explica como o uso é contabilizado, traz exemplos e mostra onde consultar o uso mensal. 1 USD antes dos impostos equivale a 1.000 créditos.

## Preços {#prices}

| Uso                         | Preço                                 | O que é contabilizado                                                                     |
| --------------------------- | ------------------------------------- | ----------------------------------------------------------------------------------------- |
| Tráfego de saída do relay   | 90 créditos por GiB                   | Dados que o relay da Delino envia ao seu computador ou a um dispositivo                   |
| Armazenamento de snapshots  | 30 créditos por GiB por mês           | Snapshots exportados, com um mínimo de 24 horas por exportação                            |
| Chamadas de API de classe A | 4.500 créditos por milhão de chamadas | Chamadas que iniciam um comando, leem ou gravam um arquivo ou criam ou alteram um recurso |
| Chamadas de API de classe B | 360 créditos por milhão de chamadas   | Chamadas que apenas consultam ou listam recursos, como dispositivos e sandboxes           |

Um GiB equivale a 1.073.741.824 bytes. Um mês de armazenamento equivale a 730 horas. Os preços não incluem impostos.

Não há cobrança pelos seguintes itens:

- Dispositivos, membros e tempo de execução dos sandboxes
- Dados transferidos diretamente entre seu computador e um dispositivo
- Discos dos sandboxes e snapshots que permanecem em um dispositivo
- A conexão entre o agente de um dispositivo e o OwnSand

### Serviços compartilhados da organização

- O SandRun cobra 5 créditos quando um trabalho de CI é iniciado em um executor do SandRun, mesmo que o trabalho falhe. Trabalhos na fila e executores ociosos não geram cobrança de créditos por trabalho. O uso do OwnSand continua sendo contabilizado separadamente.
- O SandFlow cobra 1 crédito por etapa concluída com sucesso de comando, agente, mensagem de acompanhamento, provisionamento de sandbox, execução em sandbox (incluindo códigos de saída diferentes de zero) ou snapshot. Não há cobrança por espera, aprovações, leitura e gravação de arquivos, operações de pausa, retomada e liberação, tentativas com falha e reexecução.
- O Gateway Cloud cobra 0,1 crédito por solicitação bem-sucedida a um modelo, ou 1.000 créditos por 10.000 solicitações. Uma solicitação com fallback é contabilizada apenas uma vez. Solicitações simuladas e consultas de status de lotes são gratuitas. Você paga aos provedores de modelos separadamente. A Delino não cobra pelo gateway que você hospeda.
- O SandFlow cobra 30 créditos por GiB a cada 730 horas pelo armazenamento de históricos de execução no R2. O armazenamento é contabilizado a cada 5 minutos depois que o SandFlow verifica o arquivamento de uma execução concluída com sucesso ou cancelada. Não há cobrança pelo armazenamento de históricos que ainda estão no banco de dados nem de transcrições de conversas do SandCrew.

Não há plano gratuito nem período de avaliação.

A conta de faturamento também precisa da [assinatura de US$ 10 por mês](/pt-BR/guide/accounts-billing/credit), que adiciona até 10.000 créditos a cada pagamento.

## Como o uso é contabilizado

### Tráfego de saída do relay

O OwnSand conecta seu computador diretamente ao dispositivo quando a rede permite. Caso contrário, os dados passam pelo relay, que contabiliza os dados que envia:

- Ao seu computador: a saída dos comandos e os arquivos que você lê.
- Ao dispositivo: os arquivos que você grava.

A entrada dos comandos não é contabilizada. Uma pequena parte do volume contabilizado são dados de protocolo. Se você mesmo selecionar o relay com `--transport relay` ou `OWNSAND_TRANSPORT=relay`, todos esses dados serão contabilizados.

### Armazenamento de snapshots

Quando uma exportação é concluída, o OwnSand cobra pelas primeiras 24 horas de armazenamento, a partir do intervalo de 5 minutos em que ocorreu a exportação. Excluir o snapshot antes desse prazo não reduz a cobrança. Por exemplo, uma exportação de 100 GiB custa cerca de 99 créditos mesmo que você exclua o snapshot após uma hora. Depois das primeiras 24 horas, o OwnSand mede o tamanho armazenado a cada 5 minutos até a exclusão. O armazenamento continua sendo contabilizado enquanto a organização estiver bloqueada ou suspensa.

### Chamadas de API

O console do OwnSand, a ferramenta de linha de comando, os SDKs e o SandRun fazem chamadas à API do OwnSand. Somente as chamadas bem-sucedidas são contabilizadas. Não há cobrança por chamadas rejeitadas pelo OwnSand.

| Ação                                                                                                                                                                                             | Chamadas                                                               |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------- |
| Criar, excluir, pausar ou retomar um sandbox                                                                                                                                                     | 1 de classe A por ação                                                 |
| Criar, atualizar ou excluir um pool aquecido (warm pool)                                                                                                                                         | 1 de classe A por ação                                                 |
| Criar, excluir ou exportar um snapshot, criar ou excluir um modelo                                                                                                                               | 1 de classe A por ação                                                 |
| Registrar ou remover um dispositivo, aprovar registro pelo navegador, alterar limites de um dispositivo, criar ou revogar um token ou uma chave de API, convidar um membro ou alterar uma função | 1 de classe A por ação                                                 |
| Consultar ou listar sandboxes, pools aquecidos (warm pools), snapshots, dispositivos, sessões de registro pelo navegador, membros ou chaves                                                      | 1 de classe B por chamada ou página de resultados                      |
| Abrir uma conexão direta com um sandbox                                                                                                                                                          | 1 de classe A e 1 de classe B                                          |
| Executar comandos ou transferir arquivos em uma conexão direta aberta                                                                                                                            | Nenhuma                                                                |
| Executar um comando ou ler um arquivo pelo relay                                                                                                                                                 | 1 de classe A para autorizar a operação e 1 de classe A para iniciá-la |
| Gravar um arquivo pelo relay                                                                                                                                                                     | 1 de classe A para autorizar a operação e 1 de classe A por MiB        |

- Cada execução de `delino ownsand sandbox exec`, `delino ownsand file read` ou `delino ownsand file write` abre uma nova conexão. Um programa que usa um SDK pode usar uma única conexão para vários comandos.
- Se uma tentativa de conexão direta falhar e o relay for usado, as chamadas da tentativa malsucedida também serão contabilizadas.
- Operações demoradas pelo relay geram chamadas adicionais de classe A, pois o OwnSand abre um novo fluxo aproximadamente a cada 14 minutos.
- Não há cobrança pelas seguintes chamadas: criar uma organização, listar suas organizações, aceitar um convite e consultar ou alterar o vínculo da conta de faturamento.

### Arredondamento

O OwnSand contabiliza os bytes e as chamadas com exatidão em períodos de 5 minutos. Para cada período, calcula o custo de cada tipo de uso e o arredonda para cima uma única vez, para o próximo múltiplo de 0,001 créditos. Em um mês, esse arredondamento acrescenta menos de 10 créditos por tipo de uso de cada organização.

## Exemplos

### Uma equipe pequena com um snapshot exportado

Os custos do exemplo são arredondados para o crédito mais próximo. Em um mês de 30 dias, uma organização transfere 25 GiB pelo relay, armazena um snapshot de 100 GiB durante todo o mês e faz 200.000 chamadas de classe A e 1.000.000 de chamadas de classe B.

| Uso                         | Cálculo                         | Custo              |
| --------------------------- | ------------------------------- | ------------------ |
| Tráfego de saída do relay   | 25 × 90 créditos                | 2.250 créditos     |
| Armazenamento de snapshots  | 100 × (720 ÷ 730) × 30 créditos | 2.959 créditos     |
| Chamadas de API de classe A | 0,2 × 4.500 créditos            | 900 créditos       |
| Chamadas de API de classe B | 1 × 360 créditos                | 360 créditos       |
| **Total**                   |                                 | **6.469 créditos** |

Os 10.000 créditos do pagamento da assinatura cobrem esse uso.

### Um arquivo grande transferido pelo relay

Você grava um arquivo de 10 GiB em um sandbox e não é possível estabelecer uma conexão direta.

- Tráfego de saída do relay: 10 × 90 créditos = 900 créditos
- Chamadas de classe A: cerca de 10.241 chamadas, que custam aproximadamente 46 créditos

Se for possível estabelecer uma conexão direta, o custo será inferior a 0,01 créditos, pois apenas as chamadas para abrir a conexão serão contabilizadas.

### Um snapshot mantido por 10 dias

Você exporta um snapshot de 100 GiB e o exclui após 10 dias: 100 × (240 ÷ 730) × 30 créditos ≈ 986 créditos.

## Consultar o uso de um mês {#monthly-usage}

Todos os membros da conta de faturamento podem ver o uso de todas as organizações vinculadas:

1. No [Delino Accounts](https://accounts.delino.io), abra a conta de faturamento e, em seguida, **Uso**.
2. Selecione o mês com as setas. **Mês atual** leva você de volta ao mês em curso. Cada mês começa e termina à meia-noite UTC.

A tabela mostra o serviço, a organização, o tipo de uso, a quantidade e o custo, e a página mostra o total do mês. O tráfego de saída do relay é expresso em bytes, e o armazenamento de snapshots, em bytes-segundo. Para converter bytes-segundo em GiB-mês, divida o valor por 2.821.793.513.472.000.

O **Extrato** na mesma página mostra todas as alterações do saldo, da mais recente para a mais antiga: cobranças por uso, pagamentos, créditos expirados e reembolsos.

Os proprietários e administradores de uma organização do OwnSand também podem ver o uso da organização no mês atual:

- No [console do OwnSand](https://console.delino.io/products/ownsand), abra **Configurações** e, em seguida, **Faturamento e uso**. Essa página mostra os valores em GiB e GiB-mês.
- O comando `delino ownsand billing status` mostra se a organização está autorizada, bloqueada ou suspensa. Quando executado com uma chave de API, ele não mostra o saldo nem o uso.

O uso dos últimos 10 minutos, aproximadamente, ainda não está incluído. O saldo e os custos são exibidos em créditos exatos com até três casas decimais.

Os mesmos tipos de uso têm nomes diferentes nas ferramentas:

| Delino Accounts                 | Console do OwnSand                   | `delino ownsand billing status` |
| ------------------------------- | ------------------------------------ | ------------------------------- |
| **Tráfego de saída do relay**   | **Tráfego de saída do relay**        | `relay egress`                  |
| **Armazenamento de snapshots**  | **Armazenamento de snapshots no R2** | `R2 storage`                    |
| **Chamadas de API de classe A** | **RPCs de classe A**                 | `Class A RPCs`                  |
| **Chamadas de API de classe B** | **RPCs de classe B**                 | `Class B RPCs`                  |

## Reduzir o custo

- Permita conexões diretas entre seus computadores e os dispositivos. O [guia do OwnSand](/pt-BR/guide/ownsand) descreve a rede.
- Exclua os snapshots exportados de que você não precisa. Não há cobrança pelos snapshots que permanecem em um dispositivo.
- Nos programas, use uma única conexão para vários comandos e evite listar recursos em um loop rápido.

## Próximas etapas

- [Configurar a recarga automática](/pt-BR/guide/accounts-billing/credit#automatic-top-up).
- [Quando o crédito acaba](/pt-BR/guide/accounts-billing/non-payment).
