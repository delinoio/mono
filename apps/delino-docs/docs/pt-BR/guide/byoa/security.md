# Segurança e dados

Esta página descreve o que um agente pode fazer, quem pode alterar a política, o que o BYOA armazena e quais dados saem da máquina do usuário.

## Um agente trabalha com as permissões do usuário

- O diretório de trabalho não é um sandbox. Um agente pode ler e alterar todos os arquivos que o usuário pode ler e alterar, inclusive fora desse diretório.
- As solicitações de permissão dependem do agente. [Cada agente executa algumas ações sem solicitar permissão](/pt-BR/guide/byoa/agents#permissions), e as regras nas configurações do usuário podem permitir outras ações.
- Um agente carrega a configuração do projeto no diretório de trabalho, como hooks, instruções e servidores de ferramentas. Por isso, um projeto de outra pessoa pode alterar o comportamento do agente. Abra apenas projetos em que você confia.
- A aprovação automática elimina as solicitações de permissão. No caso do Codex, ela também remove o sandbox do Codex.

Se precisar executar um agente em conteúdo no qual você não confia, use uma máquina virtual, como um [sandbox do OwnSand](/pt-BR/guide/ownsand).

## Limites de atuação em um aplicativo

| Componente   | O que pode fazer                                                                                                                                                     | O que não pode fazer                                                              |
| ------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| Código Rust  | Selecionar o executável do `byoa`, os executáveis dos agentes e os diretórios permitidos. Ativar a aprovação automática ou as opções de regras permanentes do Codex. | É considerado confiável. O BYOA não impõe limites a ele.                          |
| Conteúdo web | Listar os agentes, entrar e sair da conta, iniciar execuções nos diretórios permitidos, responder a solicitações de permissão e cancelar execuções.                  | Selecionar um executável, seus argumentos ou seu ambiente, ou alterar a política. |
| Outra janela | Usar sua própria conexão quando tiver a permissão `byoa:default`.                                                                                                    | Usar a conexão da primeira janela.                                                |

O `byoa` verifica a política novamente a cada execução. A conexão usa apenas stdin e stdout. O BYOA não abre nenhuma porta de rede.

O conteúdo web responde às solicitações de permissão. Códigos injetados no conteúdo web podem selecionar qualquer opção que o BYOA ofereça. O BYOA oferece opções de regras permanentes do Codex apenas quando o aplicativo host em Rust chama `allow_codex_persistent_rules()`. Nesse caso, um script injetado pode aprovar permanentemente um prefixo de comandos. A regra salva se aplica a todas as sessões e a todos os projetos do Codex, inclusive a comandos com argumentos adicionais. A regra continua em vigor após o fim da execução e o fechamento do aplicativo. Proteja esse conteúdo da mesma forma que protege seu código Rust.

- Não carregue conteúdo remoto em uma janela com a permissão `byoa:default`.
- Defina uma política de segurança de conteúdo.
- Renderize o texto do agente como texto. Ao renderizar Markdown, não permita HTML bruto.
- Não deixe que o conteúdo web envie um caminho que seu código Rust autorize em seguida.

## Login e credenciais

- O login é feito no programa do fornecedor. O agente armazena a credencial em seu próprio local de armazenamento.
- O BYOA nunca lê, armazena, retorna ou registra em log um token ou uma chave de API. Nenhuma mensagem tem um campo para credenciais.
- A página de login e o código do dispositivo são enviados à interface porque o usuário precisa deles. Não os registre em log.
- O BYOA usa o login existente do agente. Sair da conta no seu aplicativo encerra a sessão em todos os programas.

Para substituir uma credencial, saia da conta e entre novamente pelo BYOA ou pelo agente. Para substituir uma chave de API, altere-a na configuração do agente. Se suspeitar de um vazamento de credencial, revogue-a na sua conta com o fornecedor.

## O que é armazenado

| Dados                                         | Local                                |
| --------------------------------------------- | ------------------------------------ |
| Credenciais, configurações e regras do agente | Diretórios do agente                 |
| Sessões com prompts e respostas               | Diretórios do agente                 |
| Agente selecionado e IDs das sessões          | Seu aplicativo, caso ele os armazene |
| Dados do BYOA                                 | Nenhum                               |

Para excluir uma sessão, use o agente.

## O que sai da máquina

- O agente envia prompts, conteúdo de arquivos e saídas de comandos ao provedor do modelo. Aplicam-se os termos do fornecedor e as configurações de dados do usuário junto a esse fornecedor.
- O próprio `byoa` não estabelece nenhuma conexão de rede. A Delino não recebe prompts, dados de uso nem relatórios de erros.
- O agente pode usar a rede para fins próprios, como atualizações, pesquisas na web e servidores de ferramentas.

## Logs

O `byoa` grava o log apenas em stderr. Em um aplicativo Tauri, o plugin encaminha as linhas ao assinante do `tracing`.

O log contém os IDs das solicitações, os nomes das solicitações e dos agentes, códigos de erro, durações, IDs de processos, códigos de saída, versões dos agentes e o nome e a versão do seu aplicativo. Não contém prompts, respostas, comandos, caminhos, nomes de contas, páginas de login nem credenciais.

O `byoa` descarta a saída stderr do agente porque ela pode conter prompts e caminhos.

## Verificar um download

Cada versão tem um arquivo `SHA256SUMS`. Os executáveis para macOS são assinados e notarizados. Os executáveis para Windows não têm assinatura, portanto compare a soma de verificação:

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

Os pacotes npm têm informações de procedência, que você pode verificar com `npm audit signatures`.

## Lista de verificação para o lançamento de uma versão

- `command_path` seleciona o `byoa` que você distribui.
- A política permite apenas os diretórios selecionados pelo usuário.
- A aprovação automática está desativada ou o usuário precisa ativá-la e recebe um aviso.
- Se a política em Rust ativar as opções de regras permanentes do Codex, mostre o escopo completo de cada regra antes da aprovação.
- A permissão `byoa:default` consta apenas na configuração de recursos das janelas com conteúdo próprio do aplicativo.
- O aplicativo explica que o agente usa o plano do usuário.
- O pacote de distribuição contém os [arquivos de licença](/pt-BR/guide/byoa/distribution#configure-the-bundle).
- Você leu os [termos do fornecedor](/pt-BR/guide/byoa/agents#vendor-terms) de cada agente.

## Relatar um problema de segurança

Não relate um problema de segurança em público. [Envie um relatório privado pelo GitHub](https://github.com/delinoio/mono/security/advisories/new).
