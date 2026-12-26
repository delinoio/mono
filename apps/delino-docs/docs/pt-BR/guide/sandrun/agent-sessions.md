# Sessões de agentes

O SandRun executa sessões na nuvem de agentes de programação nos seus dispositivos. O serviço de agentes do fornecedor continua controlando a sessão e fazendo as chamadas ao modelo. Os comandos, as alterações nos arquivos e o repositório ficam em uma sandbox no seu dispositivo.

O SandRun oferece suporte ao Claude Code, ao Cursor e ao Devin em sistemas convidados Linux e macOS. O OpenAI Codex não está disponível: ele aparece na lista do console, mas não é possível salvar um perfil de executor para ele.

Se você quiser permitir que um agente no seu próprio computador use outro sistema, não precisa desta página. Use o [servidor MCP](/pt-BR/guide/sandrun/mcp).

## Requisitos de cada fornecedor

| Item                       | Claude Code                                                                                                   | Cursor                                                                        | Devin                                                                  |
| -------------------------- | ------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| Recurso do fornecedor      | [Ambientes auto-hospedados](https://code.claude.com/docs/en/self-hosted-environments), em versão beta pública | [Pools auto-hospedados](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)              |
| Plano do fornecedor        | Team ou Enterprise                                                                                            | Enterprise                                                                    | Pro, Max ou Teams                                                      |
| Função no fornecedor       | Proprietário                                                                                                  | Administrador da equipe                                                       | Administrador da conta ou função com permissão de gravação em Outposts |
| Credenciais para o SandRun | Chave do ambiente                                                                                             | Chave de API da conta de serviço                                              | Token de API e token do outpost                                        |
| Configuração no SandRun    | —                                                                                                             | Nome do pool                                                                  | Nome do outpost                                                        |
| Programa no executor       | `claude`                                                                                                      | `agent`                                                                       | `devin`                                                                |

Os planos e preços dos fornecedores podem mudar. Consulte a documentação do fornecedor.

## Como uma sessão é executada

1. Um usuário inicia uma sessão na plataforma do fornecedor e seleciona seu ambiente, pool ou outpost.
2. O fornecedor informa ao SandRun que há uma sessão em espera. O SandRun cria uma solicitação para o perfil de executor da integração.
3. O SandRun cria uma sandbox, instala o programa do agente se ele ainda não estiver instalado e o inicia exclusivamente para essa sessão.
4. O agente trabalha até que a sessão termine ou fique ociosa. Em seguida, o programa é encerrado, a solicitação passa para o estado **Encerrada** com o resultado **Concluída**, e o SandRun exclui a sandbox.

**Aviso:** Tudo o que estiver na sandbox será perdido quando a sessão terminar. Peça ao agente que faça o push do trabalho antes do fim da sessão. Se um usuário retomar uma sessão antiga, ela receberá uma nova sandbox.

## Configurar uma integração

As etapas são as mesmas para todos os fornecedores. Primeiro, prepare a plataforma do fornecedor conforme explicado nas seções abaixo.

1. No [console do SandRun](https://sandrun.delino.io), abra **Integrações** e selecione **Criar integração de agente**.
2. Selecione o **Fornecedor**, insira um **Nome** e preencha as credenciais e configurações. Selecione **Criar integração**.
3. Abra **Perfis de executor** e selecione **Criar perfil de executor**. Defina **Tipo de carga de trabalho** como **Sessão de agente** e selecione a integração em **Integração de agente**. Use uma imagem com as [ferramentas para esse fornecedor](/pt-BR/guide/sandrun/images).
4. Inicie uma sessão na plataforma do fornecedor. A página **Solicitações** mostra uma solicitação do tipo **Sessão de agente**.

O SandRun só aceita sessões enquanto a integração tiver um perfil de executor e o vínculo com o OwnSand estiver **Ativo**. Se uma integração tiver mais de um perfil, todas as sessões serão direcionadas ao perfil mais antigo. Para usar tamanhos ou sistemas diferentes, crie um ambiente, pool ou outpost para cada um, com uma integração para cada um deles.

## Claude Code

Prepare o Claude Code:

1. Um proprietário da organização no Claude abre a [página de ambientes na nuvem](https://claude.ai/admin-settings/cloud-environments) e ativa **Permitir ambientes auto-hospedados**.
2. Em **Ambientes auto-hospedados**, selecione **Novo** e insira um nome.
3. Selecione **Copiar chave do ambiente**. O Claude exibe a chave apenas uma vez. A chave expira 365 dias após a criação.

No SandRun, crie uma integração com o fornecedor Claude Code e a **Chave do ambiente**.

Para iniciar uma sessão, abra [claude.ai/code](https://claude.ai/code) e selecione seu ambiente. Também é possível iniciar sessões pelos aplicativos para dispositivos móveis e para desktop, por tarefas agendadas e pelo comando `claude --cloud`.

**Repositórios.** O executor clona o repositório via HTTPS. O SandRun não fornece nenhuma credencial do Git ao executor. Os repositórios públicos funcionam sem configurações adicionais. Para usar um repositório privado ou fazer push, a imagem deve fornecer uma credencial que funcione sem interação do usuário, por exemplo, por meio de um auxiliar de credenciais. A imagem também deve ter uma identidade do Git configurada:

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**Limites.**

- O Claude Code não oferece suporte a sistemas convidados Windows.
- Uma solicitação de sessão é válida por 15 minutos. Se nenhum executor estiver pronto nesse intervalo, a solicitação será encerrada com o resultado **Expirada**, e o Claude Code enviará uma nova solicitação. Defina a **Quantidade de executores pré-aquecidos** ou uma prioridade alta se isso ocorrer com frequência.
- Após 30 minutos de inatividade, o executor é encerrado. A próxima mensagem do usuário inicia um novo executor.
- O executor é interrompido 5 minutos antes de atingir o **TTL máximo** do perfil para que a sessão possa continuar em um novo executor.

## Cursor

A documentação do Cursor também usa o nome Grok Build para esse produto.

Prepare o Cursor:

1. Um administrador da equipe abre as configurações de máquinas auto-hospedadas no painel do Cloud Agents e ativa **Habilitar máquinas auto-hospedadas**.
2. Crie uma [conta de serviço](https://cursor.com/docs/account/enterprise/service-accounts) e uma chave de API para ela. A chave precisa de permissão para executar agentes na nuvem. Chaves de usuário e chaves pessoais não funcionam.
3. Escolha um nome para o pool, por exemplo, `sandrun-linux`. Use um pool sem repositório, que o Cursor chama de pool para qualquer repositório (any-repo). Se o pool ainda não existir, o primeiro worker o criará. Para registrá-lo antecipadamente, use a API do Cloud Agents.

No SandRun, crie uma integração com o fornecedor Cursor, a **Chave de API da conta de serviço** e o **Nome do pool auto-hospedado do Cursor**.

O SandRun mantém a chave de API. Ele fornece a cada worker um token de sessão que funciona apenas na sessão desse worker. Se você mesmo instalar a CLI do Cursor na imagem, use uma versão compatível com a opção `--auth-token-file`.

Para iniciar uma sessão, selecione o pool no aplicativo web do Cloud Agents. No Slack, adicione `pool=<pool-name>` à mensagem para o agente. Se um administrador tiver restringido o acesso ao pool a uma lista de usuários, adicione a conta de serviço do SandRun a essa lista.

**Repositórios.** O agente é iniciado no diretório pessoal, sem um repositório. O SandRun não ativa a clonagem automática do Cursor. O próprio agente deve clonar o repositório, por isso a imagem deve fornecer uma credencial do Git para repositórios privados. Você pode incluir uma regra do Cursor com as instruções de clonagem em `~/.cursor/rules` na imagem.

**Limites.**

- Após o fim de uma sessão, o worker aguarda 10 minutos pela próxima mensagem e, em seguida, é encerrado.
- Uma conta de serviço do Cursor pode monitorar no máximo 4 pools. Use outra conta de serviço para integrações adicionais.
- Quando o SandRun encerra uma solicitação em espera, por exemplo, ao atingir o tempo máximo de espera na fila, o usuário vê uma mensagem de erro na sessão do Cursor.

## Devin

Prepare o Devin:

1. No [aplicativo do Devin](https://app.devin.ai), abra **Configurações**, **Ambiente** e **Outposts** e selecione **Criar outpost**. Insira um nome e selecione a plataforma do seu perfil de executor: Linux ou macOS.
2. Copie o token do outpost. O Devin exibe o token apenas uma vez.
3. Crie um usuário de serviço com a permissão **Gravação em Outposts** e um token de API para ele. O SandRun usa esse token para receber as sessões.

No SandRun, crie uma integração com o fornecedor Devin, o **Token de API**, o **Token do outpost** e o **Nome do outpost do Devin**.

Para iniciar uma sessão, abra **Configuração** e, em seguida, **Ambiente virtual** em uma nova sessão e selecione o outpost. No Slack, use `!outpost <name>`. O outpost deve ser compartilhado.

**Repositórios.** O Devin usa o diretório `repos` dentro do diretório pessoal e clona os repositórios que ainda não estão lá. Para acelerar a inicialização, clone os repositórios grandes em `/root/repos` em uma imagem Linux ou em `/var/root/repos` em uma imagem macOS. Para repositórios privados, a imagem deve fornecer a credencial do Git.

**Limites.**

- A plataforma do outpost deve ser a mesma do sistema convidado do perfil.
- O SandRun se conecta a `api.devin.ai`. Ele não oferece suporte a uma implantação dedicada do Devin com outro endereço.
- Os recursos do navegador exigem que a imagem tenha o Chrome ou o Chromium, e as gravações de tela exigem o `ffmpeg`.

## Alterar ou excluir uma integração

Para substituir uma credencial, abra **Integrações** e selecione **Editar**. Deixar um campo em branco mantém o valor salvo. Após a substituição, o SandRun se conecta novamente ao fornecedor com o novo valor. Os executores que já foram iniciados mantêm a credencial antiga até serem encerrados.

Você só pode excluir uma integração quando nenhum perfil de executor a utiliza. Exclua o perfil primeiro. Se o SandRun ainda mantiver uma sessão do fornecedor, a exclusão falhará. Tente novamente após o fim das sessões. Após a exclusão, revogue as credenciais na plataforma do fornecedor.

## Segurança

O agente e todo o código que ele executa ficam na sandbox. Eles podem ler a credencial que o SandRun fornece ao executor:

| Fornecedor  | Credencial na sandbox                     | Credencial que permanece no SandRun |
| ----------- | ----------------------------------------- | ----------------------------------- |
| Claude Code | Uma credencial exclusiva para essa sessão | Chave do ambiente                   |
| Cursor      | Uma credencial exclusiva para essa sessão | A chave de API da conta de serviço  |
| Devin       | O token do outpost                        | Token de API                        |

**Aviso:** No Devin, o código executado em uma sessão pode ler uma credencial que conecta workers ao seu outpost. Use um outpost exclusivo para o SandRun, com o mínimo possível de permissões.

Uma sessão também tem acesso à internet e a tudo o que há na imagem.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
- [Segurança e dados](/pt-BR/guide/sandrun/security)
