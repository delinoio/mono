# Organização

Todos os produtos de uma organização usam a mesma lista de membros. O OwnSand gerencia dispositivos e sandboxes, e o SandRun gerencia perfis de executor e integrações. O SandRun usa os dispositivos do OwnSand da mesma organização, por isso você não precisa fornecer a ele uma chave de API do OwnSand.

## Funções

O gerenciamento de membros, a transferência de propriedade e a exclusão da organização são ações no nível da organização no [Delino Console](https://console.delino.io).

| Ação                                                                                            | Proprietário | Administrador | Membro         |
| ----------------------------------------------------------------------------------------------- | ------------ | ------------- | -------------- |
| Ver membros, perfis, integrações, solicitações, executores, dispositivos e eventos de auditoria | Sim          | Sim           | Sim            |
| Criar sessões de desenvolvimento e chaves de API pessoais                                       | Sim          | Sim           | Sim            |
| Executar comandos e copiar arquivos em uma sessão de desenvolvimento                            | Próprias     | Próprias      | Próprias       |
| Pausar e retomar uma sessão de desenvolvimento                                                  | Próprias     | Próprias      | Próprias       |
| Excluir uma sessão de desenvolvimento                                                           | Todas        | Todas         | Só as próprias |
| Cancelar solicitações e excluir executores                                                      | Sim          | Sim           | Não            |
| Alterar perfis de executor                                                                      | Sim          | Sim           | Não            |
| Gerenciar instalações do GitHub                                                                 | Sim          | Sim           | Não            |
| Alterar o limite de sessões de desenvolvimento                                                  | Sim          | Sim           | Não            |
| Transferir a propriedade e excluir a organização                                                | Sim          | Não           | Não            |

O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

## Convidar um membro

Em **Configurações** → **Membros**, o proprietário ou um administrador da equipe informa o e-mail do membro e compartilha o link de convite. O destinatário deve entrar com esse e-mail principal verificado e aceitar em até 7 dias.

## Alterar uma função ou remover um membro

Gerencie os membros da equipe no [Delino Console](https://console.delino.io) em **Configurações** → **Membros**. Só o proprietário pode nomear administradores ou transferir a propriedade. Um administrador pode remover membros comuns.

Quando uma pessoa sai ou é removida, o SandRun executa imediatamente as seguintes ações:

- Revoga as chaves de API pessoais da pessoa nessa organização.
- Encerra as sessões de desenvolvimento da pessoa e exclui seus sandboxes.

Os outros trabalhos, perfis de executor e integrações são mantidos.

O proprietário não pode sair nem ser removido. Transfira a propriedade primeiro.

## Chaves de API pessoais

Uma chave de API pessoal permite que um programa, como a [CLI](/pt-BR/guide/sandrun/cli) ou o [servidor MCP](/pt-BR/guide/sandrun/mcp), use sessões de desenvolvimento em seu nome. Ela funciona apenas para sessões de desenvolvimento de uma única organização. Não permite ler nem alterar outros dados.

1. Abra **Chaves de API** e selecione **Criar chave de API**.
2. Insira um nome com no máximo 64 caracteres, por exemplo, o nome do computador.
3. Em **Expira após**, selecione 30 dias, 90 dias, 365 dias ou **Nunca**. O padrão é 90 dias.
4. Selecione **Criar chave** e copie a chave. O console a mostra apenas uma vez.

Você vê apenas suas próprias chaves. Um administrador não pode ver nem revogar as chaves de outros membros, mas a remoção de um membro revoga todas as chaves dele. A lista mostra quando cada chave foi usada pela última vez.

Para substituir uma chave, crie uma nova, faça seus programas usarem a nova e selecione **Revogar** para a chave antiga. Os programas não podem usar uma chave revogada.

## Limitar as sessões de desenvolvimento por usuário

Por padrão, um membro pode criar qualquer número de sessões de desenvolvimento. Para definir um limite, abra **Configurações**, insira um número em **Limite por usuário** e selecione **Salvar limite**. O limite inclui todas as sessões que ainda não terminaram, inclusive as que estão na fila ou em pausa. Reduzir o limite não encerra as sessões existentes. Para remover o limite, limpe o campo e salve.

## Eventos de auditoria

A página **Eventos de auditoria** mostra as alterações na organização, das mais recentes às mais antigas. Todos os membros podem consultar os eventos. O SandRun os mantém por 90 dias. Cada evento inclui a data e a hora, a ação, a pessoa, o alvo e, quando aplicável, o usuário afetado. Para ações realizadas com uma chave de API, também mostra a chave. Quando outro serviço da Delino, como o SandCrew ou o SandFlow, age em nome da pessoa, o evento também mostra o ID de cliente desse serviço.

O SandRun registra as seguintes ações:

- alterações nas configurações e instalações do GitHub
- alterações nos perfis de executor
- solicitações canceladas e executores excluídos por usuários
- criação e revogação de chaves de API pessoais
- criação, pausa, retomada e exclusão de sessões de desenvolvimento

O SandRun não registra os comandos nem as transferências de arquivos das sessões de desenvolvimento. Os eventos de auditoria nunca contêm credenciais, comandos, saídas ou arquivos.

## Transferir a propriedade

Em **Configurações** → **Membros**, o proprietário pode transferir a equipe para outro membro. O antigo proprietário passa a ser administrador da organização. Verifique o acesso aos produtos após a transferência.

## Excluir a organização

Só o proprietário pode excluir a equipe em **Configurações** → **Membros**. Isso encerra permanentemente o acesso à organização em todos os produtos. Não é possível excluir uma organização pessoal separadamente.

Em cada organização do GitHub, desinstale o GitHub App do SandRun. O SandRun não pode desinstalá-lo.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/sandrun/security)
- [Usar dispositivos do OwnSand](/pt-BR/guide/sandrun/ownsand-link)
