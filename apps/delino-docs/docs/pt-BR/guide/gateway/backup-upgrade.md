# Backup e atualização

Há dois tipos de backup. Um backup do banco de dados salva toda a instalação. Um arquivo de backup do espaço de trabalho salva a configuração e o uso de um espaço de trabalho para que você possa restaurá-lo ou movê-lo.

|                   | Backup do banco de dados  | Arquivo de backup do espaço de trabalho                                            |
| ----------------- | ------------------------- | ---------------------------------------------------------------------------------- |
| Criado com        | Ferramentas do PostgreSQL | O console ou `backup.create`                                                       |
| Contém            | O estado completo         | Configuração, registros de uso, orçamentos e funções                               |
| Não contém        | A chave da instalação     | Chaves de provedor utilizáveis, chaves virtuais, sessões e solicitações            |
| Criptografado com | A chave da instalação     | Uma senha que você escolhe                                                         |
| Uso               | Recuperação do servidor   | Correção de erros em um espaço de trabalho, migração para outro espaço de trabalho |

## Fazer backup da instalação {#database}

1. Faça um backup do banco de dados PostgreSQL todos os dias, por exemplo, com `pg_dump`. O estado fica na tabela `delino_gateway_state`, e seu conteúdo é criptografado.
2. Guarde a `MASTER_KEY` em outro local. O backup é inútil sem a chave, e a chave dá acesso ao conteúdo do backup.

### Recuperar a instalação {#disaster}

Um backup do banco de dados reflete o estado em um momento do passado. Ele não registra quais chaves você revogou, quais solicitações foram executadas nem quais custos foram gerados após o backup.

1. Restaure o banco de dados e mantenha o gateway indisponível para os aplicativos.
2. Inicie um único processo do gateway com a mesma `MASTER_KEY`. Verifique `GET /readyz`.
3. Repita as revogações de chaves, funções e contas de serviço que você fez após o backup.
4. Compare o uso com os registros dos provedores e ajuste os orçamentos para contabilizar os custos ausentes.
5. Envie uma solicitação por meio de um alias simulado. Em seguida, disponibilize o gateway.

## Arquivar um espaço de trabalho {#archive}

Você precisa das permissões `view` e `manage_keys`. A senha deve ter de 12 a 1024 bytes. Não é possível abrir o arquivo sem ela.

Se um trabalho de backup usar uma conta de serviço sem a permissão `view`, use `service.create` para criar uma conta de substituição com `view` e `manage_keys`. Atualize `DELINO_GATEWAY_TOKEN` no trabalho e verifique se ele consegue criar um arquivo. Antes de revogar a conta antiga, migre os outros programas que usam o token dela e substitua as chaves virtuais que pertencem a ela.

No console, abra **Configuração**, selecione **Criar backup** e insira uma senha. Copie o valor de `Archive`.

Com a CLI:

```bash
read -rs -p 'Backup password: ' backup_password
printf '%s' "$backup_password" | jq -Rs '{Password: .}' |
  delino-gateway rpc backup.create --input - --json > workspace-backup.json
```

O arquivo contém o backup como texto em Base64. Ele não contém a senha. As chaves de provedor no arquivo de backup também são criptografadas com a chave da instalação, e a restauração nunca as utiliza.

Um arquivo pode ter até 63 MiB de texto Base64. Para um espaço de trabalho com mais dados, `backup.create` falha com o código `resource_exhausted` e a mensagem `archive_too_large`. Em vez disso, faça um [backup do banco de dados](#database).

## Restaurar um espaço de trabalho {#restore}

A restauração exige as permissões `manage` e `manage_keys`. Ela tem duas etapas: uma prévia e uma confirmação.

Uma requisição de `backup.restore` pode ter até 64 MiB, o que comporta qualquer arquivo retornado por `backup.create`. O gateway recusa uma requisição maior com o código `resource_exhausted` e não altera nada.

No console, abra a aba **Importação e backups** e selecione **Pré-visualizar restauração**. Insira a senha e o arquivo de backup, revise as alterações e selecione **Restaurar backup**.

Com a CLI:

```bash
preview="$(printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json '{Password: ., Archive: $backup[0].Archive}' |
  delino-gateway rpc backup.restore --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'

confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
printf '%s' "$backup_password" |
  jq -Rs --slurpfile backup workspace-backup.json --arg confirm "$confirmation" \
    '{Password: ., Archive: $backup[0].Archive, Confirmation: $confirm}' |
  delino-gateway rpc backup.restore --input -
unset backup_password
```

No mesmo espaço de trabalho, a restauração tem os seguintes efeitos:

- A configuração do arquivo de backup substitui a configuração atual.
- Os registros de uso do arquivo de backup são adicionados aos registros atuais.
- As funções, as chaves virtuais, os contadores de orçamento e as reservas ativas não mudam.
- As rotas que usam uma chave de provedor substituída ou revogada após o backup são removidas. Vincule-as novamente.
- Os [pools](/pt-BR/guide/gateway/account-pools#pool) de outras pessoas permanecem como estão agora. Se um pool de outra pessoa foi removido após o backup, nem o pool nem as rotas para ele são restaurados.
- A restauração falha se uma chave de provedor atual pertencer a um provedor que não consta no arquivo de backup ou que tem outra URL base nesse arquivo. Revogue essa chave primeiro.

Se outra pessoa alterar o espaço de trabalho entre as duas etapas, o gateway recusará a confirmação. Gere uma nova prévia. Uma senha incorreta retorna o código `invalid_argument`.

### Mover um espaço de trabalho {#move}

Você pode restaurar um arquivo de backup em outro espaço de trabalho, inclusive em outra instalação.

1. Interrompa o tráfego para o espaço de trabalho antigo e [liquide](/pt-BR/guide/gateway/usage#settle) todas as solicitações de resultado incerto. Não é possível mover um arquivo de backup com reservas em aberto ou solicitações sem preço.
2. Crie o arquivo de backup.
3. Crie um novo espaço de trabalho. Ele não pode ter provedores, aliases, chaves de provedor nem registros de uso.
4. Restaure o arquivo de backup no novo espaço de trabalho. Adicione `SourceWorkspace` com o ID do espaço de trabalho antigo nas duas etapas. O console tem o campo **ID do espaço de trabalho de origem para um destino vazio**.
5. Adicione as chaves de provedor, vincule as rotas e emita novas chaves virtuais. O arquivo de backup não as contém.

A restauração também transfere os custos liquidados dos orçamentos. Por padrão, nenhuma função é transferida. Para copiar funções, use uma nova equipe que tenha apenas o espaço de trabalho padrão e adicione `GrantMappings` nas duas etapas:

```json
[
  {
    "SourceUser": "<old-user-id>",
    "SourceScope": "<old-team-or-organization-id>",
    "Role": "member",
    "User": "<new-user-id>"
  }
]
```

A pessoa já deve ter uma conta na nova instalação e não pode ter acesso à nova equipe.

## Atualizar {#upgrade}

Não há garantia de compatibilidade entre versões preliminares. Primeiro, leia as notas da [versão](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true).

A versão 0.9.0 e as posteriores verificam, na inicialização, os registros armazenados de roteamento, contas e monitoramento, e não iniciam se algum registro estiver incompleto ou for inválido. Antes de atualizar de uma versão anterior, [liquide todas as solicitações de resultado incerto](/pt-BR/guide/gateway/usage#settle).

1. Anote a versão atual usando `delino-gateway version` e guarde o executável ou a imagem da versão antiga.
2. Faça um backup do banco de dados.
3. Teste a nova versão com uma cópia do banco de dados em um host separado.
4. Interrompa **todos** os processos do gateway. Nunca execute duas versões com o mesmo banco de dados ao mesmo tempo.
5. Instale a nova versão e inicie-a com as mesmas configurações.
6. Verifique `GET /readyz`, entre no console e envie uma solicitação por meio de um alias simulado. Em seguida, envie uma solicitação a um provedor real.

Se a nova versão não funcionar, interrompa-a e inicie a versão antiga. Se a nova versão tiver alterado o estado armazenado de modo que a versão antiga não consiga iniciar, restaure o backup do banco de dados e siga as instruções de [Recuperar a instalação](#disaster).

## Próximas etapas

- [Segurança e dados](/pt-BR/guide/gateway/security) descreve o que o estado contém.
