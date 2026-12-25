# Delino Gateway

O Delino Gateway é um gateway de IA auto-hospedado. Suas aplicações enviam solicitações de modelos a um único endpoint, com uma chave e um nome de modelo que você define. O gateway seleciona o provedor, adiciona a credencial do provedor, aplica seus limites e registra o custo.

**O Delino Gateway está em versão preliminar de desenvolvimento.** As interfaces podem mudar entre versões. Comece com um provedor simulado e defina limites antes de usar um provedor pago.

## A quem se destina

- **Desenvolvedores de aplicações** usam um único endpoint com o SDK da OpenAI, da Anthropic ou do Gemini. Não precisam lidar com as credenciais dos provedores.
- **Equipes de plataforma** alteram o modelo, o provedor ou a credencial associados a um nome sem precisar modificar as aplicações.
- **Responsáveis pelo orçamento** definem limites para um espaço de trabalho, um cliente, uma chave ou uma execução de agente e consultam o custo de cada solicitação.
- **Assinantes** usam várias das suas próprias assinaturas de IA com um único nome de modelo e veem quanto resta em cada uma.

## Como funciona

Um único executável, `delino-gateway`, contém o servidor, o console web e a ferramenta de linha de comando. O gateway mantém seu estado no PostgreSQL.

1. Uma aplicação envia uma solicitação com uma chave virtual e o nome de um alias.
2. O gateway verifica a chave, as políticas e os orçamentos.
3. Ele seleciona uma rota do alias e envia a solicitação ao provedor no formato original.
4. Se o provedor falhar antes do início da resposta, o gateway poderá tentar a próxima rota.
5. O gateway retorna a resposta e registra as tentativas, os tokens e o custo. Ele não armazena o prompt nem a resposta, a menos que você ative o cache de resultados.

O gateway encaminha a solicitação no formato nativo do provedor. Ele não converte uma solicitação da OpenAI em uma solicitação da Anthropic ou do Gemini.

## Conceitos

| Conceito               | Significado                                                                                                                           |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| **Instalação**         | Um banco de dados com sua chave de instalação. Um ou mais processos do gateway o utilizam.                                            |
| **Organização**        | O nível mais alto de controle de acesso. Contém equipes.                                                                              |
| **Equipe**             | Um grupo de pessoas com funções atribuídas. Contém espaços de trabalho.                                                               |
| **Espaço de trabalho** | A unidade de configuração. Provedores, aliases, chaves, políticas e dados de uso pertencem a um único espaço de trabalho.             |
| **Provedor**           | Um endpoint de API de um serviço externo e os caminhos de API que você permite. Um provedor simulado não exige conta e não tem custo. |
| **Chave do provedor**  | A credencial de uma conta no provedor externo. Ela permanece no gateway.                                                              |
| **Alias**              | O nome do modelo que as aplicações enviam. Tem uma ou mais rotas.                                                                     |
| **Rota**               | Um provedor, uma chave do provedor e um modelo do provedor, com seu preço e seus recursos.                                            |
| **Pool**               | Várias contas de provedor de uma mesma pessoa. Uma rota pode usar um pool em vez de uma única chave do provedor.                      |
| **Chave virtual**      | O token que uma aplicação usa para inferência. Funciona em um único espaço de trabalho.                                               |
| **Política**           | Regras de acesso, limites e regras de conteúdo para um espaço de trabalho, uma chave virtual ou um cliente.                           |
| **Execução**           | Uma execução de agente. As solicitações com o ID dessa execução compartilham seus limites, e você pode interrompê-la.                 |

Um token de inferência é diferente de um token de gerenciamento. Uma chave virtual não pode alterar a configuração. Uma sessão pessoal ou uma conta de serviço não pode enviar solicitações de inferência.

## Plataformas compatíveis

- As versões publicadas incluem executáveis para Linux nas arquiteturas `amd64` e `arm64` e uma imagem de contêiner para ambas as arquiteturas.
- Para outros sistemas, [compile o gateway a partir do código-fonte](/pt-BR/guide/gateway/installation#build).
- O gateway precisa de um banco de dados PostgreSQL.

## Limitações atuais

- A instalação armazena seu estado em uma única linha criptografada do banco de dados. Todas as operações de gravação precisam aguardar a conclusão umas das outras. O tempo de cada operação aumenta com o volume de dados retidos. Faça testes com sua própria carga e suas configurações de retenção antes de usar o gateway em produção.
- `GET /v1/models` retorna a lista de um único provedor, não a lista dos seus aliases.
- Um provedor simulado não oferece suporte a conexões Realtime.
- Após três falhas consecutivas, o gateway deixa de usar um modelo. Ele só volta a usar o modelo após uma verificação de integridade bem-sucedida, e essas verificações ficam desativadas por padrão. Consulte [Integridade e recuperação](/pt-BR/guide/gateway/routing#health).
- Não há garantia de compatibilidade com versões anteriores.

## Encontre uma página para sua tarefa

Configure o gateway:

- [Instale o gateway](/pt-BR/guide/gateway/installation) ou use o [Docker Compose](/pt-BR/guide/gateway/docker-compose)
- [Início rápido](/pt-BR/guide/gateway/quickstart): de um banco de dados vazio à primeira solicitação, sem uma conta de provedor
- [Provedores e chaves](/pt-BR/guide/gateway/providers): conecte um provedor real
- [Aliases e roteamento](/pt-BR/guide/gateway/routing): preços, rotas alternativas, integridade e regras de roteamento
- [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools): várias assinaturas com um único alias

Conceda acesso e defina limites:

- [Chaves virtuais](/pt-BR/guide/gateway/virtual-keys)
- [Políticas e orçamentos](/pt-BR/guide/gateway/policies)
- [Usuários e acesso](/pt-BR/guide/gateway/access)
- [Execuções de agentes](/pt-BR/guide/gateway/agent-runs)

Use e examine o gateway:

- [Conecte uma aplicação](/pt-BR/guide/gateway/applications) ou um agente de programação como o Claude Code, o Codex ou o OpenCode
- [API de inferência](/pt-BR/guide/gateway/inference-api)
- [Uso e custos](/pt-BR/guide/gateway/usage)
- [Solicitações e monitoramento](/pt-BR/guide/gateway/monitoring)

Opere o gateway:

- [Operar com um agente de IA](/pt-BR/guide/gateway/ai-agents): servidor MCP, permissões e aprovações
- [Configuração do espaço de trabalho](/pt-BR/guide/gateway/configuration): YAML, reversão, cache e tráfego espelhado
- [Implantação](/pt-BR/guide/gateway/deployment)
- [Backup e atualização](/pt-BR/guide/gateway/backup-upgrade)
- [Segurança e dados](/pt-BR/guide/gateway/security)
- [Solução de problemas](/pt-BR/guide/gateway/troubleshooting)

Consulte informações específicas:

- [Referência de comandos](/pt-BR/guide/gateway/cli)
- [Referência de configurações](/pt-BR/guide/gateway/settings)

## Gateway Cloud

O [Gateway Cloud](/pt-BR/guide/gateway/cloud) é uma versão preliminar hospedada. A Delino pode operar o gateway para você, ou você pode gerenciar a política da sua própria instalação pela nuvem.

## Licença

O Delino Gateway usa a Licença Apache 2.0. O [código-fonte](https://github.com/delinoio/mono/tree/main/oss/gateway) é público.
