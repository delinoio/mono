# Organizações e acesso

Uma organização reúne dispositivos, sandboxes, snapshots, membros e chaves de API. Os membros e as chaves de API de uma organização não podem ver outra organização. Você pode ser membro de mais de uma organização.

## Funções {#roles}

| Ação                                                             | Proprietário | Administrador | Membro | Chave de API |
| ---------------------------------------------------------------- | ------------ | ------------- | ------ | ------------ |
| Criar, usar, pausar e excluir sandboxes                          | Sim          | Sim           | Sim    | Sim          |
| Criar, exportar e excluir snapshots e modelos                    | Sim          | Sim           | Sim    | Sim          |
| Ver os dispositivos e a política de versões do agente            | Sim          | Sim           | Sim    | Sim          |
| Ver o status do faturamento                                      | Sim          | Sim           | Sim    | Sim          |
| Ver a organização e seus membros                                 | Sim          | Sim           | Sim    | Não          |
| Criar tokens de registro, definir limites e remover dispositivos | Sim          | Sim           | Não    | Não          |
| Alterar a política de versões do agente                          | Sim          | Sim           | Não    | Não          |
| Criar e revogar chaves de API                                    | Sim          | Sim           | Não    | Não          |
| Ver o saldo e o uso                                              | Sim          | Sim           | Não    | Não          |
| Vincular e desvincular uma conta de faturamento                  | Sim          | Não           | Não    | Não          |
| Transferir a propriedade, excluir a organização                  | Sim          | Não           | Não    | Não          |

O proprietário administra todos os produtos. Em **Configurações** → **Permissões**, ele concede acesso por produto aos demais membros, inclusive aos administradores da organização.

Os sandboxes, snapshots e modelos pertencem à organização, não à pessoa que os criou. Qualquer membro pode usá-los e excluí-los. Se os membros não puderem ver os sandboxes uns dos outros, use organizações separadas.

## Convidar um membro {#invite}

Em **Configurações** → **Membros**, o proprietário ou um administrador da equipe informa o e-mail do membro e compartilha o link de convite. O destinatário deve entrar com esse e-mail principal verificado e aceitar em até 7 dias.

## Alterar a função de um membro ou removê-lo {#members}

Gerencie os membros da equipe no [Delino Console](https://console.delino.io) em **Configurações** → **Membros**. Só o proprietário pode nomear administradores ou transferir a propriedade. Um administrador pode remover membros comuns.

Quando você remove um membro:

- a pessoa perde imediatamente o acesso à organização. As conexões abertas com os sandboxes são encerradas,
- os convites pendentes enviados por essa pessoa são revogados,
- os sandboxes da pessoa continuam em execução,
- as chaves de API e os tokens de registro que a pessoa criou continuam funcionando. Revogue as chaves que a pessoa conhece.

## Chaves de API {#api-keys}

Programas, tarefas de CI e a CLI usam uma chave de API. A chave pertence à organização, não a uma pessoa. Ela permite usar dispositivos, sandboxes, snapshots e modelos, mas não gerenciar membros, dispositivos nem outras chaves.

1. No console, abra **Chaves de API** e selecione **Criar chave de API**.
2. Insira um nome que identifique o programa que usa a chave e selecione **Criar chave**.
3. Copie a chave. Ela começa com `osk_`. O console a exibe apenas uma vez.
4. Armazene-a no repositório de segredos do programa e forneça-a como `OWNSAND_API_KEY`.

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

Em **Configurações** → **Membros**, o proprietário pode transferir a equipe para outro membro. O antigo proprietário passa a ser administrador da organização. Verifique o acesso aos produtos após a transferência.

**Aviso:** Transferir a propriedade desvincula a conta de faturamento. A organização fica bloqueada até que o novo proprietário vincule uma conta de faturamento. Após 3 dias sem vínculo, o OwnSand pausa os sandboxes em execução.

### Excluir a organização

Só o proprietário pode excluir a equipe em **Configurações** → **Membros**. Isso encerra permanentemente o acesso à organização em todos os produtos. Não é possível excluir uma organização pessoal separadamente.

## Eventos de auditoria {#audit}

O OwnSand registra alterações em membros, convites, dispositivos, tokens de registro, chaves de API e políticas, além do início e do encerramento dos sandboxes. Esses registros são mantidos por 90 dias. Eles não contêm comandos, saídas, arquivos nem rótulos. Esta versão não oferece página, comando nem API para consultá-los.

## Próximas etapas

- [Segurança e dados](/pt-BR/guide/ownsand/security): como o OwnSand armazena credenciais.
- [Contas e faturamento](/pt-BR/guide/accounts-billing): contas de faturamento e preços.
