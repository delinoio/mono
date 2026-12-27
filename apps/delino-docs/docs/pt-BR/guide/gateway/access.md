# Usuários e acesso

Pessoas e programas gerenciam o gateway com contas locais da sua instalação. Elas não são contas da Delino.

## Escopos

- O **proprietário da instalação** é a conta criada pelo `bootstrap`. Somente essa conta pode criar organizações, criar tokens de recuperação, ver o log de auditoria de toda a instalação e ver o status do Hybrid. Não é possível transferir essa função.
- Uma **organização** contém equipes, e uma **equipe** contém espaços de trabalho.
- Você atribui uma função em uma organização ou equipe. Uma função na organização se aplica a todas as equipes dela. Se uma pessoa também tiver uma função na equipe, a função da equipe prevalecerá nessa equipe.

Um espaço de trabalho não tem funções próprias. Para separar os acessos, use outra equipe.

## Funções {#roles}

| Permissão      | `viewer` | `member` | `admin` | `owner` | Permite                                                                                                                  |
| -------------- | -------- | -------- | ------- | ------- | ------------------------------------------------------------------------------------------------------------------------ |
| `view`         | Sim      | Sim      | Sim     | Sim     | Consultar a configuração, as solicitações, o uso e a integridade.                                                        |
| `use`          | Não      | Sim      | Sim     | Sim     | Ter uma chave virtual que funcione, fazer simulações, usar o Playground e iniciar execuções.                             |
| `manage`       | Não      | Não      | Sim     | Sim     | Alterar aliases, políticas, chaves virtuais, modelos e alertas. Consultar o log de auditoria.                            |
| `manage_keys`  | Não      | Não      | Sim     | Sim     | Alterar provedores e chaves de provedores, conectar contas próprias e alterar pools próprios, criar e restaurar backups. |
| `manage_roles` | Não      | Não      | Sim     | Sim     | Convidar pessoas e atribuir funções.                                                                                     |

Um administrador só pode atribuir as funções `viewer` e `member`. Um proprietário pode atribuir todas as funções. Você não pode alterar sua própria função, e uma organização deve manter pelo menos um proprietário.

Nas versões posteriores à 0.6.4, somente uma pessoa com o papel `owner` em uma equipe pode alterar as participações em equipes de um proprietário da organização.

No console, abra **Acesso** para ver os membros, os escopos, as contas de serviço e suas sessões. Na CLI, `identity.list` mostra as organizações, equipes, espaços de trabalho, pessoas e funções que você pode ver, com os respectivos IDs.

## Criar uma equipe ou um espaço de trabalho

Em **Acesso**, abra a aba **Organização e espaços de trabalho** e selecione **+ Criar organização**, **+ Criar equipe** ou **+ Criar espaço de trabalho**. Com a CLI:

```bash
printf '%s\n' '{"Name":"Research","Organization":"<organization-id>"}' |
  delino-gateway rpc team.create --input -
printf '%s\n' '{"Name":"Staging","Team":"<team-id>"}' |
  delino-gateway rpc workspace.create --input -
```

Uma nova equipe contém um espaço de trabalho chamado `Default`. Nesta versão, não é possível renomear nem excluir uma organização, uma equipe ou um espaço de trabalho.

Para trabalhar em outro espaço de trabalho, selecione-o na lista **Espaço de trabalho** do console ou defina `DELINO_GATEWAY_WORKSPACE` ou `--workspace`.

## Convidar uma pessoa

1. Em **Acesso**, selecione **+ Convidar usuário**. Informe o endereço de e-mail, o ID da equipe ou organização e a função. Com a CLI:

   ```bash
   printf '%s\n' '{"Email":"dev@example.org","Scope":"<team-id>","Role":"member"}' |
     delino-gateway rpc invite --input - --json
   ```

2. O resultado contém um token de convite que começa com `dgi_`. O gateway não envia e-mails. Envie o token à pessoa por um canal privado.
3. Em até 24 horas, a pessoa deve abrir o console, selecionar **Aceitar um token de convite** e inserir o token e uma senha de pelo menos 12 caracteres.

Um convite só funciona para um endereço de e-mail que ainda não tem uma conta. Se a pessoa já tiver uma conta, atribua uma função a ela em vez de enviar um convite.

## Alterar ou remover uma função

Na aba **Membros e funções**, use **Atribuir função**, **Transferir** ou **Remover função** na linha da pessoa. Com a CLI:

```bash
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>","Role":"admin"}' |
  delino-gateway rpc role.bind --input -
printf '%s\n' '{"User":"<user-id>","Scope":"<team-id>"}' |
  delino-gateway rpc role.remove --input -
```

`team.transfer` transfere uma pessoa para outra equipe em uma única etapa. É preciso informar `User`, a equipe atual em `Scope`, a nova equipe em `Team` e `Role`. A operação falha se a pessoa também tiver uma função na organização ou já tiver acesso à nova equipe.

Quando uma pessoa perde a permissão `use`, as chaves virtuais que pertencem a ela deixam de funcionar. Emita novas chaves com outro proprietário antes de remover a função.

## Contas de serviço {#service-accounts}

Use uma conta de serviço para CI, automação, [agentes de IA](/pt-BR/guide/gateway/ai-agents) e aplicações.

1. Na aba **Contas de serviço**, selecione **+ Criar conta de serviço**. Com a CLI:

   ```bash
   printf '%s\n' '{
     "Name": "deploy",
     "Scope": "<team-id>",
     "Role": "admin",
     "Permissions": ["view", "use", "manage"]
   }' | delino-gateway rpc service.create --input - --json
   ```

2. Copie o token, que começa com `dgsa_`. O gateway não voltará a exibi-lo.
3. Forneça o token ao programa por meio de `DELINO_GATEWAY_TOKEN`, junto com `DELINO_GATEWAY_WORKSPACE`.

- `Permissions` pode conter `view`, `use`, `manage` e `manage_keys`, desde que tanto a função quanto você tenham essas permissões. Inclua apenas as permissões de que o programa precisa. Uma conta de serviço não pode gerenciar pessoas, funções, equipes, espaços de trabalho, sessões nem outras contas de serviço.
- A conta de serviço pertence a você. Se você perder uma permissão, ela também a perderá.
- `Scope` é o ID de uma organização, de uma equipe ou de um único espaço de trabalho.
- `ExpiresAt` é opcional: uma data e hora como `2027-01-31T00:00:00Z`, no máximo 365 dias no futuro. Sem esse valor, o token não tem data de expiração. `identity.list` mostra a data de expiração.
- Não é possível fazer a rotação do token. Para substituí-lo, crie uma nova conta de serviço, atualize o programa e revogue a conta antiga com `service.revoke` e o respectivo `ID`. As chaves virtuais que pertencem à conta antiga deixam de funcionar ao mesmo tempo.

## Sessões e senhas

- Uma sessão pessoal dura 12 horas. Recarregar a página do console não prolonga a sessão. Após o login com senha, o console mantém a sessão quando a página é recarregada. Após um convite, uma redefinição de senha ou um login com OIDC, recarregar a página abre novamente a página de login.
- A aba **Minhas sessões** lista suas sessões. Selecione **Revogar** para encerrar uma delas. As ações da CLI são `session.list` e `session.revoke`.
- Não é possível alterar uma senha diretamente. O proprietário da instalação cria um token de recuperação com **Recuperar** ou `recover`, que começa com `dgr_`. Em até 15 minutos, a pessoa deve selecionar **Redefinir senha com token de recuperação** na página de login. A redefinição encerra todas as sessões da pessoa e remove o vínculo com o OIDC. Depois disso, a pessoa deve [confirmar novamente as próprias contas](/pt-BR/guide/gateway/account-pools#manage).
- O proprietário da instalação também pode criar um token de recuperação para a própria conta enquanto estiver conectado. Sem uma sessão e sem a senha, não há como recuperar a conta. Guarde essa senha em um gerenciador de senhas.

## Entrar com OpenID Connect {#oidc}

O operador pode permitir o login com um token de ID do seu provedor de identidade:

1. Em todos os processos do gateway, defina `OIDC_ISSUER` como o emissor HTTPS e `OIDC_CLIENT_ID` como o ID do cliente e reinicie o gateway.
2. Cada pessoa deve entrar com a senha uma vez e vincular a conta: em **Minhas sessões**, selecione **Vincular OIDC** e cole um token de ID. A ação da CLI é `oidc.link`.
3. Depois disso, a pessoa pode selecionar **OIDC** na página de login e colar um novo token de ID. A ação da CLI é `oidc.login`.

O token deve se destinar exclusivamente a esse ID de cliente e conter um endereço de e-mail verificado igual ao da conta. O gateway não redireciona para o provedor de identidade, portanto você precisa obter o token de ID por conta própria. O OIDC não cria contas.

## Log de auditoria {#audit}

O gateway registra cada operação de gerenciamento, inclusive as operações de leitura e as recusadas, com a data e a hora, o autor, a ação, o alvo, o resultado e o ID da solicitação. Ele não registra os dados de entrada.

- No console, abra **Integridade** e depois **Log de auditoria**. Na CLI, use `audit.list`. Você precisa da permissão `manage`.
- Para consultar o log de toda a instalação, o proprietário da instalação usa `audit.list` sem especificar um espaço de trabalho:

  ```bash
  env -u DELINO_GATEWAY_WORKSPACE delino-gateway rpc audit.list --json
  ```

O gateway mantém os registros por 365 dias. A [configuração `AUDIT_TTL`](/pt-BR/guide/gateway/settings) altera esse período.

O gateway mantém no máximo 1.000 registros de chamadas sem um autor conectado, como falhas de login, e no máximo 1.000 registros de chamadas recusadas de autores conectados. Quando um limite é atingido, ele remove o registro mais antigo desse tipo. Sem um espaço de trabalho, `audit.list` também retorna o número total de chamadas recusadas para cada ação e resultado, em registros com `Count`.

## Próximos passos

- [Chaves virtuais](/pt-BR/guide/gateway/virtual-keys) explica como conceder às aplicações acesso aos modelos.
- [Segurança e dados](/pt-BR/guide/gateway/security) lista todas as credenciais e explica como fazer a rotação delas.
