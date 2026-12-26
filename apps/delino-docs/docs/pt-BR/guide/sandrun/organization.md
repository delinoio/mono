# Organização

Uma organização no SandRun tem seus próprios membros, chaves, configurações e histórico. Você gerencia tudo isso no [console do SandRun](https://sandrun.delino.io).

## Funções

| Ação                                                                                            | Proprietário | Administrador | Membro         |
| ----------------------------------------------------------------------------------------------- | ------------ | ------------- | -------------- |
| Ver membros, perfis, integrações, solicitações, executores, dispositivos e eventos de auditoria | Sim          | Sim           | Sim            |
| Criar sessões de desenvolvimento e chaves de API pessoais                                       | Sim          | Sim           | Sim            |
| Executar comandos e copiar arquivos em uma sessão de desenvolvimento                            | Próprias     | Próprias      | Próprias       |
| Pausar e retomar uma sessão de desenvolvimento                                                  | Próprias     | Próprias      | Próprias       |
| Excluir uma sessão de desenvolvimento                                                           | Todas        | Todas         | Só as próprias |
| Cancelar solicitações e excluir executores                                                      | Sim          | Sim           | Não            |
| Alterar perfis de executor                                                                      | Sim          | Sim           | Não            |
| Alterar o vínculo com o OwnSand, as instalações do GitHub e as integrações de agentes           | Sim          | Sim           | Não            |
| Convidar e remover membros e alterar funções                                                    | Sim          | Sim           | Não            |
| Alterar o limite de sessões de desenvolvimento                                                  | Sim          | Sim           | Não            |
| Transferir a propriedade e excluir a organização                                                | Sim          | Não           | Não            |

Cada organização tem exatamente um proprietário. A função no OwnSand não afeta a função no SandRun.

Ninguém pode ler uma credencial salva. O console mostra apenas quando ela foi definida.

## Convidar um membro

1. Abra **Membros** e selecione **Convidar alguém**.
2. Selecione a **Função**: **Administrador** ou **Membro**. Selecione **Criar link**.
3. Copie o link e envie-o à pessoa. O console mostra o link apenas uma vez.

O link é válido para uma única pessoa e expira após 7 dias. A pessoa abre o link, entra com uma conta Delino e seleciona **Entrar na organização**. O SandRun não envia e-mail.

Para cancelar um convite, selecione **Revogar** na lista de convites pendentes. O SandRun também revoga os convites pendentes que uma pessoa criou quando ela sai da organização ou deixa de ser administradora ou proprietária.

## Alterar uma função ou remover um membro

Na página **Membros**, selecione uma função na linha do membro ou selecione **Remover**. Para sair da organização, selecione **Sair da organização**.

Quando uma pessoa sai ou é removida, o SandRun executa imediatamente as seguintes ações:

- Revoga as chaves de API pessoais e os convites pendentes da pessoa nessa organização.
- Encerra as sessões de desenvolvimento da pessoa e exclui seus sandboxes.

Os perfis de executor, as integrações e os demais trabalhos não são afetados. Se a pessoa conhecia a chave de API do OwnSand ou uma credencial de fornecedor, substitua a chave ou a credencial.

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

A página **Eventos de auditoria** mostra as alterações na organização, das mais recentes às mais antigas. Todos os membros podem consultar os eventos. O SandRun os mantém por 90 dias. Cada evento inclui a data e a hora, a ação, a pessoa, o alvo e, quando aplicável, o usuário afetado. Para ações realizadas com uma chave de API, também mostra a chave.

O SandRun registra as seguintes ações:

- criação e exclusão da organização, transferência de propriedade e alterações nas configurações
- convites, entrada de novos membros, alterações de funções e remoções
- alterações no vínculo com o OwnSand, nas instalações do GitHub, nas integrações de agentes e nas respectivas credenciais
- alterações nos perfis de executor
- solicitações canceladas e executores excluídos por usuários
- criação e revogação de chaves de API pessoais
- criação e exclusão de sessões de desenvolvimento

O SandRun não registra os comandos nem as transferências de arquivos das sessões de desenvolvimento. Os eventos de auditoria nunca contêm credenciais, comandos, saídas ou arquivos.

## Transferir a propriedade

1. O novo proprietário deve ser membro da organização.
2. Abra **Configurações**, selecione a pessoa em **Novo proprietário** e selecione **Transferir**.

Você se torna administrador. Somente o novo proprietário pode devolver a propriedade a você.

## Excluir a organização

**Aviso:** Não é possível desfazer esta ação. O SandRun cancela todas as solicitações em espera, exclui todos os executores e remove todos os membros, chaves, integrações e perfis.

1. Abra **Configurações** e selecione **Excluir organização**.
2. Em cada organização do GitHub, desinstale o GitHub App do SandRun. O SandRun não pode desinstalá-lo.
3. Revogue a chave de API do OwnSand no console do OwnSand e as credenciais dos fornecedores nas respectivas plataformas.

Se um dispositivo estiver offline ou um fornecedor não responder, a exclusão poderá falhar, pois o SandRun precisa primeiro excluir os sandboxes e devolver as sessões ao fornecedor. Tente novamente mais tarde.

A organização do OwnSand, seus dispositivos e seus modelos não são afetados.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/sandrun/security)
- [Vínculo com o OwnSand](/pt-BR/guide/sandrun/ownsand-link)
