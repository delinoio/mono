# Segurança e dados

Esta página descreve o que o gateway armazena, quais dados saem dele e como substituir cada credencial.

## Dados que o gateway armazena

O estado fica na tabela `delino_gateway_state` do PostgreSQL. A tabela `delino_gateway_documents` contém uma cópia do catálogo público do models.dev. O gateway criptografa o conteúdo com AES-256-GCM e a chave de instalação antes de gravá-lo no banco de dados. Um administrador do banco de dados sem a `MASTER_KEY` não consegue ler o conteúdo.

| Dados                                                                    | Forma de armazenamento                                 | Retenção                               |
| ------------------------------------------------------------------------ | ------------------------------------------------------ | -------------------------------------- |
| Configuração, organizações, endereços de e-mail e funções                | Criptografados com o estado                            | Até você alterá-los                    |
| Senhas                                                                   | Hash PBKDF2-SHA256 com 600.000 iterações               | Até a redefinição                      |
| Chaves de provedores                                                     | Criptografadas uma segunda vez, por espaço de trabalho | Até você revogá-las                    |
| Suas próprias contas: plano, uso e a sua declaração de que a conta é sua | Criptografados com o estado                            | Até você remover a conta               |
| Chaves virtuais, sessões, tokens de serviço e de uso único               | Apenas o hash SHA-256                                  | Chaves: permanentes. Sessões: 12 horas |
| Detalhes da solicitação: rota, status, tempos, tokens e custo            | Criptografados com o estado                            | 30 dias                                |
| Registros de uso com rótulos e IDs de clientes                           | Criptografados com o estado                            | 365 dias                               |
| Log de auditoria                                                         | Criptografado com o estado                             | 365 dias                               |
| IDs de arquivos, lotes, vídeos e respostas armazenadas                   | Criptografados com o estado                            | Até expirarem ou serem excluídos       |

Nas [Configurações](/pt-BR/guide/gateway/settings), você pode alterar os períodos de retenção.

## Dados que o gateway não armazena

- O gateway não armazena prompts, respostas, arquivos nem argumentos de ferramentas. A única exceção é o [cache de resultados](/pt-BR/guide/gateway/configuration#cache), que fica desativado por padrão e armazena respostas criptografadas.
- Logs, métricas e rastreamentos contêm IDs de solicitações, códigos e durações. Não contêm conteúdo, tokens nem mensagens de erro dos provedores.
- O gateway não envia dados de telemetria à Delino.

Os rótulos, IDs de clientes e IDs de sessão vêm dos seus aplicativos. Não inclua dados pessoais nem segredos neles. O ID de sessão é armazenado apenas como hash.

## Dados que saem do gateway

| Destino                                       | Dados                                                                                                                                                                    |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Provedor de modelos                           | O corpo da solicitação, alguns [cabeçalhos de protocolo](/pt-BR/guide/gateway/inference-api#request-headers) e a chave do provedor.                                      |
| Segundo provedor de modelos                   | Uma cópia de algumas solicitações, somente se o [tráfego espelhado](/pt-BR/guide/gateway/configuration#shadow) estiver ativado.                                          |
| Armazenamentos de segredos                    | Solicitações dos segredos cadastrados e chaves virtuais após a rotação.                                                                                                  |
| models.dev                                    | Uma vez por dia, uma solicitação do catálogo público de modelos, sem dados sobre a sua instalação. [`MODELS_DEV_URL`](/pt-BR/guide/gateway/settings) pode interrompê-la. |
| API de uso do OpenCode Go e do MiniMax M Plan | Solicitações com a sua chave do provedor para consultar o uso do plano, somente para as suas [próprias contas](/pt-BR/guide/gateway/account-pools#windows).              |
| Webhooks                                      | Dados do evento: ID do espaço de trabalho, escopo, regra e números.                                                                                                      |
| Coletor OTLP                                  | Um span com o ID da solicitação para cada solicitação.                                                                                                                   |
| Gateway Cloud, Hybrid                         | A política publicada, o status e os totais por hora. Consulte [a lista](/pt-BR/guide/gateway/cloud#hybrid-data).                                                         |

O provedor processa as entradas de acordo com seus próprios termos e políticas de retenção. Confira essas condições antes de enviar dados de clientes. Uma regra de acesso para [regiões e retenção](/pt-BR/guide/gateway/policies#access) compara apenas os valores que você informou.

Na [inferência hospedada](/pt-BR/guide/gateway/cloud#hosted), as solicitações passam pelos servidores da Delino. Aplicam-se as mesmas regras de armazenamento, e a Delino mantém a chave de instalação.

## Proteção do gateway

- As chaves virtuais e os tokens de gerenciamento são separados. Um aplicativo com uma chave virtual não pode ler nem alterar a configuração.
- Se o preço ou o recurso for desconhecido, o modelo estiver desatualizado ou faltar uma permissão, o gateway recusa a solicitação em vez de fazer a chamada.
- O gateway envia a chave do provedor apenas para a URL base cadastrada e não segue redirecionamentos.
- Uma das suas [próprias contas](/pt-BR/guide/gateway/account-pools#rules) responde somente às chaves virtuais do proprietário dela. Um administrador não pode usá-la.
- Um agente de IA que usa o [servidor MCP](/pt-BR/guide/gateway/ai-agents) nunca recebe uma chave do provedor.
- O console mantém a sessão em um cookie que os scripts não podem ler (`HttpOnly`, `SameSite=Strict` e `Secure` em conexões HTTPS). Ele não usa servidores externos.
- Bloquear ou permitir uma chamada de ferramenta é uma decisão que se aplica apenas à solicitação ao modelo. O programa que executa a ferramenta deve verificar a permissão novamente.

Você é responsável pelo TLS, pela restrição de acesso a `/metrics`, pelo acesso ao banco de dados e pelo gerenciador de segredos. Consulte [Implantação](/pt-BR/guide/gateway/deployment).

## Substituir uma credencial {#rotate}

| Credencial                                             | Prefixo     | Como substituir                                                                                                                  |
| ------------------------------------------------------ | ----------- | -------------------------------------------------------------------------------------------------------------------------------- |
| Chave virtual                                          | `dgv_`      | [Faça a rotação da chave](/pt-BR/guide/gateway/virtual-keys#rotate), com um período de sobreposição, se necessário.              |
| Chave efêmera                                          | `dge_`      | Revogue a chave e emita uma nova.                                                                                                |
| Chave do provedor                                      | Do provedor | [Salve um novo segredo](/pt-BR/guide/gateway/providers#rotate) com o mesmo nome.                                                 |
| Chave do provedor da sua própria conta                 | Do provedor | `delino-gateway account reconnect`. Consulte [Pools das suas próprias contas](/pt-BR/guide/gateway/account-pools#manage).        |
| Token de conta de serviço                              | `dgsa_`     | Crie uma nova conta de serviço e revogue a antiga.                                                                               |
| Sessão pessoal                                         | `dgs_`      | Revogue a sessão em **Minhas sessões** e entre novamente.                                                                        |
| Senha                                                  | Nenhum      | O proprietário da instalação [cria um token de recuperação](/pt-BR/guide/gateway/access).                                        |
| Token e chave de assinatura do Hybrid                  | `dgh_`      | `delino-gateway cloud rotate`. Consulte [Gateway Cloud](/pt-BR/guide/gateway/cloud#hybrid).                                      |
| Segredo de webhook, token do armazenamento de segredos | Nenhum      | Altere a configuração em todos os processos e reinicie o gateway.                                                                |
| Senha do banco de dados                                | Nenhum      | Altere a senha no PostgreSQL e em `DATABASE_URL` e reinicie o gateway.                                                           |
| Chave de instalação `MASTER_KEY`                       | Nenhum      | Não é possível substituí-la. Crie uma nova instalação e [mova os espaços de trabalho](/pt-BR/guide/gateway/backup-upgrade#move). |

## Se uma credencial for exposta

1. Revogue-a imediatamente. No caso de uma chave de provedor, revogue-a primeiro no provedor.
2. Abra **Integridade** e, em seguida, **Log de auditoria** e procure operações que você não reconhece. No caso de uma chave virtual, verifique as solicitações e o custo dela.
3. Se uma execução de agente tiver usado a credencial, [interrompa a execução](/pt-BR/guide/gateway/agent-runs#stop) e o respectivo processo.
4. Emita uma nova credencial apenas com as permissões e os limites de que ela precisa.

Se a `MASTER_KEY` e uma cópia do banco de dados forem expostas juntas, alguém poderá ler todas as chaves dos provedores e todo o estado. Revogue todas as chaves dos provedores e crie uma nova instalação.

## Relatar um problema de segurança

Não relate um problema de segurança em público. [Envie um relatório privado no GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Próximas etapas

- [Usuários e acesso](/pt-BR/guide/gateway/access) descreve as funções e as contas de serviço.
- [Implantação](/pt-BR/guide/gateway/deployment) traz uma lista de verificação para produção.
