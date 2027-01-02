# Segurança e dados

Esta página explica como o OwnSand isola os sandboxes, onde armazena os dados e como substituir credenciais.

## Isolamento {#isolation}

- Cada sandbox é uma máquina virtual separada com kernel, disco e memória próprios. O agente nunca executa um comando de um sandbox diretamente no dispositivo.
- Os comandos têm todos os privilégios no sandbox, mas nenhum no dispositivo.
- Um sandbox não consegue acessar o dispositivo, outros sandboxes nem suas redes privadas. Consulte [Rede](/pt-BR/guide/ownsand/networking#blocked).
- Um sandbox não recebe nenhuma credencial do dispositivo nem do OwnSand.
- No Linux, o processo do Firecracker de cada sandbox é executado como um usuário separado, sem privilégios de root, em uma [jail](/pt-BR/guide/ownsand/linux-devices#jail). Isso requer a versão 0.4.0 do agente ou posterior. As versões anteriores executam o Firecracker como root.

Aplicam-se as seguintes limitações:

- O agente é executado com privilégios de administrador porque inicia máquinas virtuais e define regras de rede. Se você executar código não confiável, use dispositivos que não façam mais nada e não contenham dados importantes.
- Um sandbox com acesso de saída pode enviar à internet todos os dados que contém. Forneça a ele apenas os dados necessários ou use o modo de rede `none`.
- Qualquer pessoa com acesso ao OwnSand, assim como qualquer chave de API, pode executar comandos em todos os sandboxes da organização, exceto nos que o SandRun cria. Use organizações separadas para equipes que não devem ver o trabalho umas das outras.

## Onde os dados são armazenados {#data}

| Dados                                                          | Local                                                                       |
| -------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Discos e memória dos sandboxes                                 | No dispositivo, até o encerramento do sandbox                               |
| Snapshots locais e imagens base                                | No dispositivo, até você excluí-los ou remover o dispositivo                |
| Snapshots exportados                                           | No armazenamento em nuvem da Delino (Cloudflare R2), até você excluí-los    |
| Saída dos comandos                                             | Na memória do dispositivo, até 10 minutos após o término do comando         |
| Chave privada do dispositivo                                   | Somente no dispositivo                                                      |
| Organização, membros, funções e nomes de dispositivos e chaves | Delino Accounts, OwnSand                                                    |
| Estado, recursos, rótulos e horários de sandboxes e snapshots  | Plano de controle do OwnSand. Sandboxes encerrados são mantidos por 30 dias |
| Eventos de auditoria                                           | Plano de controle do OwnSand, por 90 dias                                   |
| Chaves de API e tokens de registro                             | Plano de controle do OwnSand, apenas como hashes e prefixos curtos          |

O OwnSand não criptografa os discos, snapshots e imagens no dispositivo. Ative a criptografia de disco do sistema operacional, como LUKS, FileVault ou BitLocker.

## O que sai dos seus dispositivos {#transfer}

- **Dados de controle:** O agente envia ao plano de controle o estado do dispositivo e de seus sandboxes: o nome do host, o sistema operacional, a capacidade, a carga atual da CPU e a memória disponível, os resultados das verificações e os estados dos sandboxes. Ele não envia comandos, saídas nem arquivos.
- **Comandos, saídas e arquivos:** São enviados ao computador que usa o sandbox. Em uma conexão direta, esses dados são criptografados entre o computador e o dispositivo, e a Delino não os recebe.
- **Relay:** Se não for possível estabelecer uma conexão direta, o relay encaminha os dados. As conexões com o relay usam TLS, mas ele pode ler os dados que encaminha. Ele não armazena os dados nem os registra em logs. Para nunca usar o relay, defina `OWNSAND_TRANSPORT=peer-to-peer` na CLI ou `ownsand.TransportPeerToPeer` no SDK Go.
- **Snapshots exportados:** O dispositivo envia o snapshot completo. O OwnSand nunca exporta um snapshot sem que alguém solicite.
- **Endereços de rede:** Para estabelecer uma conexão direta, o computador e o dispositivo trocam seus endereços IP por meio do plano de controle.

Os logs do agente e da CLI não contêm comandos, saídas, conteúdo de arquivos nem credenciais.

## Credenciais {#credentials}

| Credencial           | Formato                | Validade                                                                               | Permissão                                                   |
| -------------------- | ---------------------- | -------------------------------------------------------------------------------------- | ----------------------------------------------------------- |
| Chave de API         | Começa com `osk_`      | Até ser revogada. Uma chave pessoal também exige que o titular tenha acesso ao OwnSand | Usar sandboxes, snapshots e modelos; consultar dispositivos |
| Token de registro    | Começa com `ose_`      | Uso único, por no máximo 24 horas                                                      | Adicionar um dispositivo                                    |
| Chave do dispositivo | Arquivo no dispositivo | Até que o dispositivo seja removido ou redefinido                                      | Conectar-se como esse dispositivo                           |

Para convidar uma pessoa para uma equipe, o proprietário ou um administrador da equipe informa o e-mail dela em **Configurações** → **Membros** e compartilha o link de convite. O destinatário deve entrar com esse e-mail principal verificado e aceitar em até 7 dias.

Copie a nova chave de API ou o token de registro assim que aparecer. A exibição ocorre uma única vez.

### Substituir uma credencial {#rotate}

- **Chave de API:** Crie uma chave, atualize os programas e revogue a chave antiga. Consulte as [instruções](/pt-BR/guide/ownsand/organizations#api-keys) em Organizações e acesso.
- **Token de registro ou convite:** Selecione **Revogar** no console. Não é possível revogar um token que um dispositivo já usou. Nesse caso, remova o dispositivo.
- **Chave do dispositivo:** Não é possível substituir apenas a chave. [Remova o dispositivo](/pt-BR/guide/ownsand/manage-devices#remove), redefina-o se necessário e registre-o novamente. Ele perderá seus sandboxes, snapshots locais e imagens base.

### Se uma credencial for roubada

1. Revogue a chave de API ou remova o dispositivo no console. O OwnSand encerra as conexões abertas da chave ou do dispositivo. Só o titular pode revogar uma chave pessoal. Para interromper a chave pessoal de outra pessoa, remova o acesso dela ao OwnSand ou remova-a da organização.
2. Na lista de sandboxes, selecione **Mostrar sandboxes encerrados**, procure sandboxes que você não reconhece e exclua-os.
3. Substitua todos os segredos que estavam nos sandboxes e snapshots. Qualquer pessoa com a chave podia lê-los.
4. Se um membro saiu da organização, revogue as chaves de API da organização que essa pessoa conhecia.

## Segredos nos sandboxes {#secrets}

- Não inclua segredos em rótulos nem nos nomes de modelos e chaves de API.
- Não inclua segredos nos argumentos de um comando nem em `--env`. Outros usuários do mesmo computador podem ver os argumentos dos seus processos.
- Envie os segredos como arquivo: `delino ownsand file write <sandbox-id> /root/token --mode 0600 < token.txt`.
- Exclua os segredos do disco antes de criar um snapshot. Um snapshot também contém os arquivos gravados antes da sua criação.

## Atualizações do agente e licenças {#updates}

O agente instala apenas versões com assinatura válida e hash correto. A chave pública está incorporada ao agente. Os executáveis para macOS são assinados e notarizados pela Apple. Cada versão inclui um arquivo `SHA256SUMS`.

A CLI e o SDK usam a licença Apache 2.0. O agente do dispositivo e o utilitário auxiliar do sistema convidado incluído nas imagens usam a Functional Source License (`FSL-1.1-ALv2`). Sua organização é responsável pelas licenças dos sistemas operacionais e programas contidos nas imagens.

## Relatar um problema de segurança

Não relate um problema de segurança em público. [Envie um relatório privado pelo GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Próximas etapas

- [Organizações e acesso](/pt-BR/guide/ownsand/organizations): funções e chaves de API.
- [Rede](/pt-BR/guide/ownsand/networking): destinos bloqueados e regras de firewall.
