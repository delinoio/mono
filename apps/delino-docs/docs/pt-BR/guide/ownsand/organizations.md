# Organizações e acesso

Uma organização reúne dispositivos, sandboxes, snapshots, membros e chaves de API. Os membros e as chaves de API de uma organização não podem ver outra organização. Você pode ser membro de mais de uma organização.

## Funções {#roles}

O proprietário administra todos os produtos. As demais pessoas, inclusive os administradores da organização, só podem usar o OwnSand se o proprietário conceder acesso em **Configurações** → **Permissões** no Delino Console. O proprietário escolhe **Administrador** ou **Membro**. A tabela abaixo se refere a essas funções.

| Ação                                                                         | Proprietário | Administrador | Membro | Chave de API |
| ---------------------------------------------------------------------------- | ------------ | ------------- | ------ | ------------ |
| Criar, usar, pausar e excluir sandboxes                                      | Sim          | Sim           | Sim    | Sim          |
| Gerenciar pools pré-aquecidos                                                | Sim          | Sim           | Sim    | Sim          |
| Criar, exportar e excluir snapshots e modelos                                | Sim          | Sim           | Sim    | Sim          |
| Ver os dispositivos e a política de versões do agente                        | Sim          | Sim           | Sim    | Sim          |
| Ver o status do faturamento                                                  | Sim          | Sim           | Sim    | Sim          |
| Ver a organização e seus membros                                             | Sim          | Sim           | Sim    | Não          |
| Adicionar e remover dispositivos, criar tokens de registro e definir limites | Sim          | Sim           | Não    | Não          |
| Alterar a política de versões do agente                                      | Sim          | Sim           | Não    | Não          |
| Criar e revogar chaves de API da organização                                 | Sim          | Sim           | Não    | Não          |
| Criar e revogar suas próprias chaves de API pessoais                         | Sim          | Sim           | Sim    | Não          |
| Ver o saldo e o uso                                                          | Sim          | Sim           | Não    | Não          |
| Vincular uma conta de faturamento                                            | Sim          | Não           | Não    | Não          |
| Transferir a propriedade, excluir a organização                              | Sim          | Não           | Não    | Não          |

Os sandboxes, snapshots e modelos pertencem à organização, não à pessoa que os criou. Qualquer pessoa com acesso ao OwnSand, assim como qualquer chave de API, pode usá-los e excluí-los. A exceção são os sandboxes que o [SandRun](/pt-BR/guide/sandrun) cria para seus executores e sessões de desenvolvimento, aos quais só o SandRun tem acesso. Se os membros não puderem ver os sandboxes uns dos outros, use organizações separadas.

## Convidar um membro {#invite}

Em **Configurações** → **Membros**, o proprietário ou um administrador da equipe informa o e-mail da pessoa e compartilha o link de convite. O destinatário deve entrar com esse e-mail principal verificado e aceitar em até 7 dias.

## Alterar a função de um membro ou removê-lo {#members}

Gerencie os membros da equipe no [Delino Console](https://console.delino.io) em **Configurações** → **Membros**. Só o proprietário pode nomear administradores ou transferir a propriedade. Um administrador pode remover membros comuns.

Quando você remove um membro:

- a pessoa perde imediatamente o acesso à organização, e as conexões abertas dela com os sandboxes são encerradas logo depois,
- os convites pendentes enviados por essa pessoa são revogados,
- os sandboxes comuns do OwnSand da pessoa continuam em execução (sandboxes criados para o SandCrew são excluídos quando o proprietário perde o acesso),
- as chaves de API pessoais e os tokens de registro não usados da pessoa param de funcionar,
- as chaves de API da organização que a pessoa criou continuam funcionando. Revogue as chaves que a pessoa conhece.

## Chaves de API {#api-keys}

Programas, tarefas de CI e a CLI usam uma chave de API. Há dois tipos:

- Uma **chave da organização** pertence à organização. Proprietários e administradores gerenciam essas chaves. Ela continua funcionando depois que a pessoa que a criou sai da organização.
- Uma **chave pessoal** pertence a você. Qualquer pessoa com acesso ao OwnSand pode criar e revogar as próprias chaves. Ela só funciona enquanto você tiver esse acesso, e o OwnSand a revoga quando você sai da organização.

Os dois tipos permitem usar sandboxes, snapshots e modelos, além de consultar dispositivos. Não permitem gerenciar membros, dispositivos nem outras chaves.

1. No console, abra **Chaves de API**. Proprietários e administradores veem primeiro as chaves da organização e podem selecionar **Chaves de API pessoais** para gerenciar as próprias. Membros veem apenas as suas chaves pessoais.
2. Selecione **Criar chave de API**.
3. Insira um nome que identifique o programa que usa a chave e selecione **Criar chave**.
4. Copie a chave. Ela começa com `osk_`. O console a exibe apenas uma vez.
5. Armazene-a no repositório de segredos do programa e forneça-a como `OWNSAND_API_KEY`.

A chave não expira, e não é possível restringir suas permissões. Use uma chave separada para cada programa, para poder substituir uma sem afetar os outros.

Para substituir uma chave:

1. Crie uma nova chave e forneça-a ao programa.
2. Verifique se o programa funciona com a nova chave.
3. Selecione **Revogar** ao lado da chave antiga e confirme a ação. Os programas que usam a chave antiga param de funcionar imediatamente.

Não é possível restaurar uma chave revogada.

## Configurações da organização {#settings}

| Aba em **Configurações** | Conteúdo                                                                                                       |
| ------------------------ | -------------------------------------------------------------------------------------------------------------- |
| **Geral e política**     | ID da organização, sua função e a [política de versões do agente](/pt-BR/guide/ownsand/manage-devices#updates) |
| **Faturamento e uso**    | Conta de faturamento, saldo e uso do mês. Para proprietários e administradores                                 |

### Transferir a propriedade

Em **Configurações** → **Membros**, o proprietário pode transferir a equipe para outro membro. O antigo proprietário passa a ser administrador da organização e perde o acesso aos produtos até que o novo proprietário o conceda novamente em **Configurações** → **Permissões**.

**Aviso:** Antes de transferir ou excluir uma equipe, desvincule a conta de faturamento no Delino Accounts: abra **Organizações** na conta de faturamento, digite o slug da organização e selecione **Desvincular serviços**. A organização fica bloqueada até que o novo proprietário vincule uma conta de faturamento. Se uma conta de faturamento for desvinculada novamente antes de se completarem 30 dias desde a última desvinculação, a organização será suspensa imediatamente. Nos demais casos, uma organização com o faturamento em dia tem 72 horas antes da suspensão. Quando o OwnSand suspende a organização, ele pausa os sandboxes em execução e rejeita comandos e transferências de arquivos.

### Excluir a organização

Só o proprietário pode excluir a equipe em **Configurações** → **Membros**. Isso encerra permanentemente o acesso à organização em todos os produtos. Não é possível excluir uma organização pessoal separadamente.

## Eventos de auditoria {#audit}

O OwnSand registra alterações em dispositivos, tokens de registro, chaves de API e políticas, além do início e do encerramento dos sandboxes. Esses registros são mantidos por 90 dias. Eles não contêm comandos, saídas, arquivos nem rótulos. Você não pode visualizar eventos de auditoria no console, na CLI nem na API nesta versão.

## Próximas etapas

- [Segurança e dados](/pt-BR/guide/ownsand/security): como o OwnSand armazena credenciais.
- [Contas e faturamento](/pt-BR/guide/accounts-billing): contas de faturamento e preços.
