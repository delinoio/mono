# GitHub Actions

O SandRun executa jobs do GitHub Actions nos seus dispositivos. Quando o GitHub coloca na fila um job com um rótulo do SandRun, o SandRun inicia um novo sandbox, registra-o como um executor auto-hospedado para um único job e o exclui após a conclusão do job.

## Antes de começar

Você precisa de:

- Uma organização do GitHub em github.com e uma conta do GitHub com acesso de administrador a ela, como a de um proprietário da organização. O SandRun só conecta a organização para uma conta assim. Não há suporte para contas pessoais nem para o GitHub Enterprise Server.
- Acesso de administrador ao SandRun na sua organização Delino e dispositivos do OwnSand nessa organização. Consulte [Usar dispositivos do OwnSand](/pt-BR/guide/sandrun/ownsand-link).
- Uma imagem que atenda aos [requisitos para jobs do GitHub Actions](/pt-BR/guide/sandrun/images). A imagem base do BusyBox não atende a esses requisitos.
- Uma conta de faturamento com assinatura ativa e créditos, à qual sua organização da Delino esteja vinculada. Cada job que começa em um executor do SandRun custa 5 créditos. Consulte [Configurar o faturamento](/pt-BR/guide/accounts-billing#set-up-billing).

## Conectar uma organização do GitHub

1. No [console do SandRun](https://console.delino.io/products/sandrun), abra **Integrações** e selecione **Conectar GitHub**.
2. No GitHub, selecione a organização. Selecione todos os repositórios ou apenas aqueles cujos jobs você quer executar com o SandRun. Instale o aplicativo e aprove a solicitação.
3. O GitHub redireciona você para o console do SandRun, que vincula a instalação. Se o console solicitar uma organização, selecione a organização do SandRun em que você iniciou o processo e selecione **Vincular instalação**.

A seção **GitHub** de **Integrações** mostra a organização com o status **Ativa** e o respectivo grupo de executores.

O link aberto por **Conectar GitHub** só pode ser usado uma vez e expira após 10 minutos. Se ele expirar, recomece em **Integrações**. Uma organização do GitHub só pode ser vinculada a uma organização do SandRun. Uma organização do SandRun pode se conectar a mais de uma organização do GitHub.

O aplicativo tem as seguintes permissões:

| Permissão                                         | Uso                                                                                                         |
| ------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| Organização, executores auto-hospedados: gravação | Criar e remover executores, listar grupos de executores e verificar seu acesso de administrador ao conectar |
| Repositório, ações: leitura                       | Receber um evento quando um job entra na fila, começa ou termina                                            |
| Repositório, metadados: leitura                   | O GitHub exige essa permissão de todos os aplicativos                                                       |

O aplicativo não pode ler seu código. Cada job obtém acesso ao repositório com seu próprio `GITHUB_TOKEN`, como em qualquer executor.

## Selecionar os repositórios

Um job só é executado no SandRun quando as duas condições a seguir são atendidas:

- O GitHub App está instalado no repositório. Caso contrário, o SandRun não vê o job. Você pode alterar os repositórios nas configurações do aplicativo no GitHub.
- O grupo de executores permite o acesso do repositório. O SandRun registra seus executores no grupo **Default**, a menos que você selecione outro.

Para usar outro grupo de executores, primeiro crie-o no GitHub. O GitHub só permite grupos adicionais nos planos Team e Enterprise. Em seguida, abra **Integrações**, selecione **Alterar grupo de executores** e selecione o grupo. Os executores iniciados após a alteração usam o novo grupo.

## Criar um perfil de executor

1. Abra **Perfis de executores** e selecione **Criar perfil de executor**.
2. Defina **Tipo de carga de trabalho** como **Job do GitHub** e preencha os outros campos. A página [Perfis de executor](/pt-BR/guide/sandrun/profiles) explica esses campos.
3. Salve o perfil. A lista mostra o rótulo para `runs-on`, com um botão para copiá-lo.

O rótulo é formado por `sandrun-` seguido do nome do perfil. Defina o **TTL máximo** com um valor maior que a duração do seu job mais longo, pois um sandbox que atinge esse limite é interrompido no meio do job.

## Usar o rótulo em um fluxo de trabalho

Para um perfil chamado `linux-build`:

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Regras para `runs-on`:

- Use exatamente um rótulo do SandRun. Você pode adicionar `self-hosted`, por exemplo, `runs-on: [self-hosted, sandrun-linux-build]`.
- Não adicione outros rótulos, como `linux` ou `x64`. O SandRun ignora jobs com esses rótulos, e eles permanecem na fila do GitHub.
- O rótulo deve corresponder ao nome de um perfil existente. O SandRun ignora todos os outros nomes.

Para executar um job em dois sistemas, coloque os dois rótulos em uma matriz:

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## O que você vê durante a execução de um job

1. O GitHub mostra o job na fila. As páginas **Visão geral** e **Solicitações** do SandRun mostram uma solicitação com o status **Na fila**, o repositório e o nome do job.
2. O SandRun cria um sandbox e inicia o programa do executor. A página **Executores** mostra os status **Criando**, **Preparando** e **Aguardando trabalho**. A primeira inicialização de uma imagem sem o programa do executor demora mais porque o SandRun precisa instalá-lo.
3. O GitHub atribui o job a um executor. O status da solicitação muda para **Em execução** e o do executor para **Ocupado**. O nome do executor é formado por `sandrun-` seguido do ID do executor no GitHub.
4. O job termina. O status da solicitação muda para **Encerrada**, com o motivo **Concluída**, tanto para jobs bem-sucedidos quanto para os que falharam. Os logs e o resultado do job estão disponíveis no GitHub.

É o GitHub, e não o SandRun, que seleciona o executor de um job. Quando dois jobs com o mesmo rótulo estão na fila, o executor que o SandRun iniciou para um deles pode receber o outro. O SandRun inicia um executor para cada job na fila, de modo que cada job tenha um executor.

## Cancelamento, limites de tempo e reexecuções

| Evento                                                                      | Resultado                                                                                                                                                                                               |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Você cancela o fluxo de trabalho enquanto o job está na fila                | A solicitação é encerrada com o status **Cancelada**. O SandRun remove o executor que não é mais necessário.                                                                                            |
| Você cancela o fluxo de trabalho durante a execução do job                  | O GitHub interrompe o job no executor. O SandRun exclui o sandbox.                                                                                                                                      |
| O job atinge o limite de `timeout-minutes`                                  | O GitHub cancela o job. O valor padrão do GitHub é de 360 minutos.                                                                                                                                      |
| A solicitação ultrapassa o **Tempo máximo de espera na fila**               | A solicitação é encerrada com o status **Expirada**. O SandRun não inicia um executor para ela, mas o job permanece na fila do GitHub até que um executor o receba ou o GitHub o encerre após 24 horas. |
| Um administrador seleciona **Cancelar** para uma solicitação na fila        | O mesmo que acima: o job permanece na fila do GitHub. Cancele o fluxo de trabalho também no GitHub.                                                                                                     |
| O sandbox atinge o **TTL máximo** ou a conexão com um dispositivo é perdida | O executor desaparece. O GitHub marca o job como tendo falhado após perder a conexão.                                                                                                                   |
| Você executa o job novamente                                                | O GitHub cria um novo job, então o SandRun cria uma nova solicitação e um novo sandbox.                                                                                                                 |

## Dados entre jobs

Cada job começa com um novo sandbox. Os arquivos, contêineres e caches de ferramentas do job anterior não ficam disponíveis. Para manter dados entre jobs, use estes métodos:

- `actions/cache` e `actions/upload-artifact` salvam os dados no GitHub.
- Um [modelo](/pt-BR/guide/sandrun/images) contém as ferramentas e dependências de que todos os jobs precisam.

## Recursos que exigem configuração adicional

- **Jobs em contêineres, contêineres de serviço e ações do Docker:** o GitHub só oferece suporte a esses recursos no Linux com Docker. O SandRun não instala nem inicia o Docker. Só use esses recursos se você já os tiver testado com sua imagem.
- **Ações de configuração**, como `actions/setup-node`, baixam a ferramenta em cada job. Para economizar esse tempo, instale a ferramenta na imagem.
- **Homebrew no macOS:** os jobs são executados como `root`, e o Homebrew se recusa a ser executado como `root`. Instale os pacotes na imagem.
- **Jobs no Windows:** não disponíveis.

## Repositórios públicos e forks

**Aviso:** um pull request de um fork pode executar seu próprio código em um executor auto-hospedado. Cada job tem uma nova máquina virtual e não pode se conectar à sua rede local, mas pode usar os recursos do seu dispositivo e a internet. O GitHub recomenda executores auto-hospedados apenas para repositórios privados.

- Cada grupo de executores no GitHub tem uma configuração que permite o uso por repositórios públicos. Mantenha-a desativada, a menos que você aceite o risco.
- Nas configurações do Actions da organização do GitHub, exija aprovação para fluxos de trabalho de colaboradores externos.
- Não inclua segredos na imagem. Todo código executado no job pode lê-los.

## Suspender, desinstalar ou desconectar

- Quando você suspende o aplicativo no GitHub, o status da instalação muda para **Suspensa**. O SandRun cancela as solicitações dessa instalação que estão na fila e ignora novos jobs até que você reative o aplicativo.
- Quando você desinstala o aplicativo no GitHub, o status da instalação muda para **Excluída**. Selecione **Desvincular** para removê-la da lista.
- Quando você seleciona **Desvincular** em **Integrações**, o SandRun cancela as solicitações na fila e exclui os executores que estão aguardando trabalho. Os jobs em executores ocupados ainda podem ser concluídos no GitHub, mas o SandRun deixa de exibi-los. O aplicativo permanece instalado no GitHub.

Para conectar novamente a mesma organização do GitHub, desinstale o aplicativo no GitHub e selecione **Conectar GitHub**.

Se você renomear a organização do GitHub e novos executores não iniciarem, desvincule a instalação e conecte-a novamente.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Fila e executores](/pt-BR/guide/sandrun/queue)
- [Solução de problemas](/pt-BR/guide/sandrun/troubleshooting)
