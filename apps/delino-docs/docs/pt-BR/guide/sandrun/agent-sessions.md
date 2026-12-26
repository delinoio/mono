# Sessões de agentes

O SandRun executa sessões na nuvem de agentes de programação nos seus dispositivos. O serviço de agentes do fornecedor continua controlando a sessão e fazendo as chamadas ao modelo. Os comandos, as alterações nos arquivos e o repositório ficam em uma sandbox no seu dispositivo.

O SandRun oferece suporte ao Cursor e ao Devin em sistemas convidados Linux e macOS. O OpenAI Codex não está disponível: o console o exibe na lista, mas não é possível salvar um perfil de executor para ele.

O SandRun não executa mais sessões do Claude Code. Se você tiver uma integração com o Claude Code, exclua os perfis de executor dela e depois a própria integração, e revogue a chave do ambiente no Claude.

Se quiser permitir que um agente no seu próprio computador use outro sistema, você não precisa desta página. Use o [servidor MCP](/pt-BR/guide/sandrun/mcp).

## Requisitos de cada fornecedor

| Item                       | Cursor                                                                        | Devin                                                                  |
| -------------------------- | ----------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| Recurso do fornecedor      | [Pools auto-hospedados](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)              |
| Plano do fornecedor        | Enterprise                                                                    | Pro, Max ou Teams                                                      |
| Função no fornecedor       | Administrador da equipe                                                       | Administrador da conta ou função com permissão de gravação em Outposts |
| Credenciais para o SandRun | Chave de API da conta de serviço                                              | Token de API e token do outpost                                        |
| Configuração no SandRun    | Nome do pool                                                                  | Nome do outpost                                                        |
| Programa no executor       | `agent`                                                                       | `devin`                                                                |

Os planos e preços dos fornecedores podem mudar. Consulte a documentação do fornecedor.

## Como uma sessão é executada

1. Um usuário inicia uma sessão no serviço do fornecedor e seleciona seu ambiente, pool ou outpost.
2. O fornecedor informa ao SandRun que há uma sessão aguardando. O SandRun cria uma solicitação para o perfil de executor da integração.
3. O SandRun cria uma sandbox, instala o programa do agente se ele ainda não estiver instalado e o inicia exclusivamente para essa sessão.
4. O agente trabalha até que a sessão termine ou fique ociosa. Em seguida, o programa é encerrado, a solicitação passa para o estado **Encerrada** com o resultado **Concluída**, e o SandRun exclui a sandbox.

**Aviso:** Todo o conteúdo da sandbox é perdido quando a sessão termina. Peça ao agente que faça o push das alterações antes do fim da sessão. Se um usuário retomar uma sessão antiga, ela receberá uma nova sandbox.

## Configurar uma integração

As etapas são as mesmas para todos os fornecedores. Primeiro, prepare o serviço do fornecedor conforme explicado nas seções abaixo.

1. No [console do SandRun](https://sandrun.delino.io), abra **Integrações** e selecione **Criar integração de agente**.
2. Selecione o **Fornecedor**, insira um **Nome** e preencha as credenciais e configurações. Selecione **Criar integração**.
3. Abra **Perfis de executor** e selecione **Criar perfil de executor**. Defina **Tipo de carga de trabalho** como **Sessão de agente** e selecione a integração em **Integração de agente**. Use uma imagem com as [ferramentas para esse fornecedor](/pt-BR/guide/sandrun/images).
4. Inicie uma sessão no serviço do fornecedor. A página **Solicitações** exibirá uma solicitação do tipo **Sessão de agente**.

O SandRun só aceita sessões enquanto a integração tiver um perfil de executor e o vínculo com o OwnSand estiver **Ativo**. Se uma integração tiver mais de um perfil, todas as sessões serão encaminhadas para o perfil mais antigo. Para usar tamanhos ou sistemas diferentes, crie um ambiente, pool ou outpost para cada um, com uma integração para cada um deles.

## Cursor

A documentação do Cursor também usa o nome Grok Build para esse produto.

Prepare o Cursor:

1. Um administrador da equipe abre as configurações de máquinas auto-hospedadas no painel do Cloud Agents e ativa **Habilitar máquinas auto-hospedadas**.
2. Crie uma [conta de serviço](https://cursor.com/docs/account/enterprise/service-accounts) e uma chave de API para ela. A chave precisa de permissão para executar agentes na nuvem. Chaves de usuário e chaves pessoais não funcionam.
3. Escolha um nome para o pool, por exemplo, `sandrun-linux`. Use um pool sem repositório associado, que o Cursor chama de pool any-repo. Se o pool ainda não existir, o primeiro worker o criará. Para registrá-lo antecipadamente, use a API do Cloud Agents.

No SandRun, crie uma integração com o fornecedor Cursor, a **Chave de API da conta de serviço** e o **Nome do pool auto-hospedado do Cursor**.

Para iniciar uma sessão, selecione o pool no aplicativo web do Cloud Agents. No Slack, adicione `pool=<pool-name>` à mensagem para o agente. Se um administrador tiver restringido o acesso ao pool a uma lista de usuários, adicione a conta de serviço do SandRun a essa lista.

**Repositórios.** O agente é iniciado no diretório pessoal, sem um repositório. O SandRun não ativa a clonagem automática do Cursor. O próprio agente precisa clonar o repositório, portanto a imagem deve fornecer uma credencial do Git para repositórios privados. Você pode incluir na imagem uma regra do Cursor com as instruções de clonagem em `~/.cursor/rules`.

**Limites.**

- Após o fim de uma sessão, o worker aguarda 10 minutos pela próxima mensagem e então é encerrado.
- Uma conta de serviço do Cursor pode monitorar no máximo 4 pools. Use outra conta de serviço para adicionar mais integrações.
- Quando o SandRun encerra uma solicitação em espera, por exemplo, ao atingir o tempo máximo de espera na fila, o usuário vê uma mensagem de erro na sessão do Cursor.

## Devin

Prepare o Devin:

1. No [aplicativo do Devin](https://app.devin.ai), abra **Configurações**, **Ambiente** e **Outposts** e selecione **Criar outpost**. Insira um nome e selecione a plataforma do seu perfil de executor: Linux ou macOS.
2. Copie o token do outpost. O Devin o exibe apenas uma vez.
3. Crie um usuário de serviço com a permissão **Gravação em Outposts** e um token de API para ele. O SandRun usa esse token para receber as sessões.

No SandRun, crie uma integração com o fornecedor Devin, o **Token de API**, o **Token do outpost** e o **Nome do outpost do Devin**.

Para iniciar uma sessão, abra **Configuração** e depois **Ambiente virtual** em uma nova sessão e selecione o outpost. No Slack, use `!outpost <name>`. O outpost precisa ser compartilhado.

**Repositórios.** O Devin usa o diretório `repos` no diretório pessoal e clona os repositórios ausentes. Para acelerar a inicialização, clone os repositórios grandes em `/root/repos` na imagem do Linux ou em `/var/root/repos` na imagem do macOS. Para repositórios privados, a imagem deve fornecer a credencial do Git.

**Limites.**

- A plataforma do outpost deve ser a mesma do sistema convidado do perfil.
- O SandRun se conecta a `api.devin.ai`. Ele não oferece suporte a uma implantação dedicada do Devin com outro endereço.
- Os recursos de navegador exigem o Chrome ou o Chromium na imagem, e as gravações de tela exigem o `ffmpeg`.

## Alterar ou excluir uma integração

Para substituir uma credencial, abra **Integrações** e selecione **Editar**. Se deixar um campo vazio, o valor salvo será mantido. Após a substituição, o SandRun se conecta novamente ao fornecedor com o novo valor. Os executores que já foram iniciados mantêm a credencial antiga até serem encerrados.

Você só pode excluir uma integração quando nenhum perfil de executor a estiver usando. Exclua o perfil primeiro. Se o SandRun ainda mantiver uma sessão do fornecedor, a exclusão falhará. Tente novamente após o fim das sessões. Após a exclusão, revogue as credenciais no serviço do fornecedor.

## Segurança

O agente e todo o código que ele executa ficam na sandbox. Eles podem ler a credencial que o SandRun fornece ao executor:

| Fornecedor | Credencial na sandbox              | Credencial que permanece no SandRun |
| ---------- | ---------------------------------- | ----------------------------------- |
| Cursor     | A chave de API da conta de serviço | —                                   |
| Devin      | O token do outpost                 | Token de API                        |

**Aviso:** Tanto no Cursor quanto no Devin, o código executado em uma sessão pode ler uma credencial que conecta os workers ao seu pool ou outpost. Use uma conta de serviço e um outpost exclusivos para o SandRun, com o mínimo possível de permissões.

Uma sessão também tem acesso à internet e a todo o conteúdo da imagem.

## Próximas etapas

- [Imagens de executor](/pt-BR/guide/sandrun/images)
- [Perfis de executor](/pt-BR/guide/sandrun/profiles)
- [Segurança e dados](/pt-BR/guide/sandrun/security)
