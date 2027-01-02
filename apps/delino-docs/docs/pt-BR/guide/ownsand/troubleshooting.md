# Solução de problemas

Encontre a mensagem ou o sintoma e aplique a solução. Comece com estes comandos:

- No dispositivo: execute `ownsand-agent status` como root ou administrador. Depois, leia o [log do agente](/pt-BR/guide/ownsand/agent#files).
- No seu computador: execute o comando da CLI novamente com `--verbose`.

## Registro {#enrollment}

| Mensagem                                                            | Causa e solução                                                                                                                                                                                       |
| ------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid enrollment token`                                          | O token está incorreto, expirou, foi revogado ou já foi usado. Crie outro                                                                                                                             |
| `the enrollment token is empty`                                     | Você pressionou Enter sem informar um token ou o arquivo do token está vazio                                                                                                                          |
| `enrollment link expired or closed. Run ownsand-agent enroll again` | O link não foi aprovado em até 10 minutos ou não está mais disponível. Execute o comando novamente e aprove o novo link                                                                               |
| `this device is already enrolled; run ... reset first`              | A máquina pertence a uma organização. Remova-a dessa organização e [redefina o dispositivo](/pt-BR/guide/ownsand/manage-devices#reset)                                                                |
| `billing account required` ou `billing blocked`                     | A organização não pode adicionar dispositivos no momento. Consulte [Faturamento](#billing)                                                                                                            |
| `enrollment timed out`, `connection refused` ou `no such host`      | O dispositivo não consegue acessar `ownsand-relay.api.delino.io` pela porta TCP 443. Verifique o [firewall](/pt-BR/guide/ownsand/networking#firewall) e execute o comando novamente com o mesmo token |
| `permission denied` para o diretório de estado                      | Execute o comando como root ou administrador                                                                                                                                                          |

## Dispositivo offline {#offline}

1. Verifique se o serviço está em execução. Use os comandos para [Linux](/pt-BR/guide/ownsand/linux-devices#service), [macOS](/pt-BR/guide/ownsand/macos-devices#service) ou [Windows](/pt-BR/guide/ownsand/windows-devices#service).
2. Leia o final do log.

| Mensagem do log ou sintoma                                   | Causa e solução                                                                                                                                                           |
| ------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is not enrolled`                                 | O registro está ausente ou o dispositivo foi removido. O serviço é encerrado com o código 3. Registre o dispositivo e inicie o serviço                                    |
| `open state directory failed`                                | O agente não consegue usar o diretório de dados. Verifique se ele está em um disco disponível e se apenas o root ou os administradores são proprietários do diretório     |
| `sandbox runtime unavailable`                                | Leia o campo `error` da mensagem. Se você definiu `OWNSAND_AGENT_RUNTIME`, remova essa variável e reinstale o serviço                                                     |
| `invalid OWNSAND_AGENT_LOG_LEVEL`                            | Use `debug`, `info`, `warn` ou `error` e reinstale o serviço                                                                                                              |
| Erros de conexão recorrentes                                 | Um firewall bloqueia a porta TCP 443 ou um proxy não oferece suporte a HTTP/2 de ponta a ponta                                                                            |
| O dispositivo se conecta e se desconecta repetidamente       | Duas máquinas podem ter a mesma identidade, por exemplo, após a cópia de um disco. [Redefina](/pt-BR/guide/ownsand/manage-devices#reset) uma delas e registre-a novamente |
| O dispositivo é um notebook ou um Mac que entra em suspensão | Desative a suspensão                                                                                                                                                      |

## Verificações do dispositivo {#device-checks}

`ownsand-agent status` lista as verificações do dispositivo. Uma verificação com o status `failed` limita os sandboxes que o dispositivo pode executar.

| Verificação                  | Dispositivo | Solução                                                                                                                                                                                    |
| ---------------------------- | ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `kvm-access`                 | Linux       | `/dev/kvm` não existe ou não está acessível. Ative a virtualização no firmware ou a virtualização aninhada em um ambiente de nuvem. Verifique se o módulo KVM do kernel está carregado     |
| `firecracker-binary`         | Linux       | Instale o Firecracker `v1.17.0` em um diretório que esteja no `PATH` do serviço, como `/usr/local/bin`                                                                                     |
| `firecracker-jail`           | Linux       | O agente não consegue isolar o Firecracker. Execute o serviço como root com todas as capabilities, como faz a [definição de serviço fornecida](/pt-BR/guide/ownsand/linux-devices#service) |
| `outbound-network`           | Linux       | Instale os programas indicados nos detalhes (`ip` ou `nft`) e execute o serviço como root. Os sandboxes com o modo de rede `none` continuam funcionando                                    |
| `linux-base-image`           | Todos       | Execute `ownsand-agent image install` ou copie os seus próprios `vmlinux` e `rootfs.ext4` para o [diretório de imagens](/pt-BR/guide/ownsand/base-images#linux-image)                      |
| `virtualization-framework`   | macOS       | O Mac não consegue iniciar máquinas virtuais, por exemplo, porque ele próprio é uma máquina virtual                                                                                        |
| `virtualization-entitlement` | macOS       | A assinatura do agente está ausente ou foi alterada. Reinstale o arquivo original da versão publicada                                                                                      |
| `macos-base-image`           | macOS       | Necessária apenas para sandboxes macOS. [Crie a imagem](/pt-BR/guide/ownsand/macos-devices#macos-base-image)                                                                               |
| `hyper-v`                    | Windows     | Ative o Hyper-V e reinicie o computador. Execute o agente como serviço ou em um prompt com privilégios elevados                                                                            |
| `windows-base-image`         | Windows     | Necessária apenas para sandboxes Windows. [Crie a imagem](/pt-BR/guide/ownsand/windows-devices#windows-base-image)                                                                         |

Se o status mostrar `Capabilities: unknown`, o agente em execução ainda não se conectou.

## Nenhum dispositivo pode executar o sandbox {#placement-errors}

A mensagem começa com `no device can run the sandbox:` e termina com um motivo. Mesmo que você tenha mais de um dispositivo, a mensagem mostrará apenas um motivo.

Estes motivos têm o código `failed_precondition`. Altere a solicitação ou o dispositivo:

| Motivo                                                                                                                                                              | Solução                                                                                                                              |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| `no enrolled device`                                                                                                                                                | Adicione um dispositivo                                                                                                              |
| `the request has more vCPUs than the device vCPU limit`, `the request needs more memory than the device limit`, `the request needs more disk than the device limit` | Solicite menos recursos ou aumente os [limites](/pt-BR/guide/ownsand/manage-devices#limits). Os limites de um dispositivo novo são 0 |
| `the device has not built the base image`                                                                                                                           | Instale a imagem base no dispositivo                                                                                                 |
| `the device does not support the guest OS`, `the device does not support macOS guests`                                                                              | Use um dispositivo da [lista de dispositivos compatíveis](/pt-BR/guide/ownsand) ou corrija uma verificação que falhou                |
| `the request needs more disk than a Hyper-V Linux guest supports`, `the request needs more disk than a Hyper-V Windows guest supports`                              | Solicite um disco menor. Em um dispositivo Windows, o disco de um sandbox Linux pode ter no máximo 2040 GiB                          |
| `the device cannot provide outbound networking`                                                                                                                     | Corrija a verificação `outbound-network` ou use `--network none`                                                                     |
| `Windows guests require NONE networking`                                                                                                                            | Use `--network none`                                                                                                                 |
| `macOS guests need an Apple silicon Mac`                                                                                                                            | Use um dispositivo Mac                                                                                                               |
| `host OS does not match`, `architecture does not match`                                                                                                             | Altere `--os` ou `--arch`                                                                                                            |
| `the snapshot is not on this device and is not exported`                                                                                                            | Exporte o snapshot ou remova `--device`                                                                                              |
| `the snapshot needs a device with the same OS and architecture`                                                                                                     | Use um dispositivo semelhante ao original                                                                                            |
| `the device does not support the snapshot's macOS hardware model`                                                                                                   | Use o Mac original ou crie o snapshot no outro Mac                                                                                   |
| `the device lacks the virtualization entitlement`                                                                                                                   | Reinstale o agente original para macOS                                                                                               |

Estes motivos têm o código `unavailable`. Tente novamente mais tarde:

| Motivo                                                                                                                               | Solução                                                                                                                                                                                                 |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the device is offline`                                                                                                              | Consulte [Dispositivo offline](#offline)                                                                                                                                                                |
| `the device paused new work`                                                                                                         | Novos trabalhos foram pausados localmente no dispositivo (por exemplo, em um aplicativo desktop local como o Lino). Retome nesse dispositivo quando ele estiver pronto para aceitar sandboxes novamente |
| `running sandboxes hold the vCPU capacity`, `running sandboxes hold the memory capacity`, `running sandboxes hold the disk capacity` | Aguarde ou exclua sandboxes. Os sandboxes pausados também consomem recursos                                                                                                                             |
| `the device does not have enough free disk space`                                                                                    | Exclua snapshots ou libere espaço no disco do dispositivo                                                                                                                                               |
| `the host has insufficient available memory`                                                                                         | O computador tem menos memória livre do que o sandbox precisa. Feche programas no dispositivo ou solicite menos memória                                                                                 |
| `the device already runs two macOS guests`                                                                                           | Aguarde ou exclua um sandbox macOS                                                                                                                                                                      |
| `a running sandbox uses the macOS machine identifier of the snapshot`                                                                | Apenas um sandbox macOS derivado do mesmo original pode ser executado por vez. Aguarde ou exclua o outro                                                                                                |
| `the device has not reported its capabilities`                                                                                       | O agente se conectou há pouco tempo. Tente novamente em um minuto                                                                                                                                       |
| `the device is draining for an agent update`, `the device is installing an agent update`, `the device runs a revoked agent version`  | Aguarde até que os sandboxes atuais sejam encerrados e a [atualização](/pt-BR/guide/ownsand/manage-devices#updates) seja instalada                                                                      |

O erro `device not found` significa que `--device` especifica um dispositivo que não existe nesta organização.

## O sandbox é encerrado com a mensagem "Falha na criação" {#create-failed}

O OwnSand não envia a causa ao console nem à CLI. Procure `sandbox create failed` e o ID do sandbox no log do agente. Em um dispositivo Linux:

```sh
sudo journalctl -u ownsand-agent | grep 'sandbox create failed' | tail
```

Causas comuns:

- **O disco é pequeno demais.** O log contém `the Linux base image needs at least` ou `the snapshot disk needs at least` e o tamanho necessário. Solicite um disco maior. Para um sandbox macOS ou Windows, compare o tamanho do disco com o da imagem.
- **O sistema convidado não responde.** O sandbox permanece no estado de criação por algum tempo e depois falha. Na sua própria imagem Linux, verifique se `/sbin/init` é o programa auxiliar do sistema convidado, se esse programa é um executável estático para a arquitetura do dispositivo e se a imagem não tem tabela de partições.
- **Não foi possível preparar a jail.** No Linux, o diretório de estado está em um sistema de arquivos montado com `noexec` ou `nodev`, ou o Firecracker não é um executável estático. Consulte [Jail do Firecracker](/pt-BR/guide/ownsand/linux-devices#jail).
- **Não foi possível iniciar a rede.** No Linux, uma interface do dispositivo usa um endereço no intervalo `172.30.0.0/16` ou o `nft` informou um erro. Teste com `--network none`.
- **O dispositivo não tem espaço livre em disco ou um limite mudou.** Verifique o espaço livre em disco e os limites do dispositivo.
- **Falha no download de um snapshot exportado.** Verifique se o dispositivo consegue acessar `*.r2.cloudflarestorage.com`.

## O sandbox é encerrado inesperadamente {#ended}

| Motivo                          | Causa e solução                                                                                                                                                       |
| ------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **TTL de inatividade expirado** | Nenhum comando foi executado e nenhum arquivo foi copiado. Um processo em segundo plano não conta. Use um TTL de inatividade maior ou mantenha um comando em execução |
| **TTL máximo expirado**         | O sandbox atingiu seu limite de duração. O tempo em pausa também conta                                                                                                |
| **Perdido no dispositivo**      | O agente ou o dispositivo foi reiniciado, uma atualização do sistema operacional reiniciou o computador ou o sistema no sandbox travou ou foi desligado               |
| **Dispositivo removido**        | Um administrador removeu o dispositivo                                                                                                                                |

## Comandos e arquivos {#operations}

| Mensagem                                                                                                      | Causa e solução                                                                                                                                                                       |
| ------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `the command could not start (program-not-found)`                                                             | O programa não existe no sandbox ou não está no `PATH`. A imagem Linux pequena contém apenas o BusyBox                                                                                |
| `program interpreter is not available`                                                                        | O programa precisa de bibliotecas compartilhadas ou de um interpretador que a imagem não contém. Use uma [imagem maior](/pt-BR/guide/ownsand/larger-linux-image)                      |
| `the command could not start (permission-denied)`                                                             | O arquivo não é executável. Defina o modo com `file write --mode 0755`                                                                                                                |
| `sandbox is not in a state that allows this request`                                                          | O sandbox está pausado ou sendo encerrado. Se estiver pausado, retome-o                                                                                                               |
| `Sandbox <id> is paused; waiting until it resumes. ...`                                                       | O `sandbox exec` está esperando um sandbox pausado. Retome o sandbox ou pressione Ctrl+C                                                                                              |
| `operation expired, or the caller's clock may be behind`, `operation ID is more than 5 minutes in the future` | Os relógios do seu computador e do dispositivo estão diferentes. O relógio do seu computador pode estar no máximo 15 minutos atrasado ou 5 minutos adiantado. Corrija a hora em ambos |
| `write: parent directory does not exist`                                                                      | Primeiro, crie o diretório com um comando                                                                                                                                             |
| `write: target is a directory`                                                                                | Informe o caminho completo do arquivo, não o do diretório                                                                                                                             |
| `read: path is not a regular file`                                                                            | Empacote o diretório com `tar` e leia o arquivo resultante                                                                                                                            |
| `no space left on the guest disk`                                                                             | Exclua arquivos ou crie um sandbox com um disco maior. Uma leitura também exige espaço para uma cópia                                                                                 |
| `warning: output was lost`                                                                                    | O comando gerou mais dados de saída do que a conexão conseguiu transferir. Grave a saída em um arquivo                                                                                |
| `data path: ...` e código de saída 255                                                                        | A conexão falhou. Antes de executar o comando novamente, verifique no sandbox se ele já foi executado                                                                                 |
| Cada comando leva cerca de 10 segundos para iniciar                                                           | O relay só é usado depois que a conexão direta falha. Permita o tráfego UDP ou defina `OWNSAND_TRANSPORT=relay`                                                                       |

## Pausa, retomada, snapshots e modelos {#snapshots}

| Mensagem                                                                                                 | Causa e solução                                                                             |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------- |
| `the agent did not confirm the sandbox command`, `the agent did not confirm the requested sandbox state` | O dispositivo não respondeu em 60 segundos. Verifique o estado do sandbox e tente novamente |
| `the sandbox's device is offline`, `the sandbox's device has no live agent channel`                      | Consulte [Dispositivo offline](#offline)                                                    |
| `PauseSandbox is not allowed in state ...` e mensagens semelhantes                                       | O sandbox não está em execução nem pausado                                                  |
| `only a ready snapshot can be exported`, `only a ready snapshot can back a template`                     | Aguarde até que o snapshot esteja pronto. Se houver falha, crie outro                       |
| `a template references the snapshot`                                                                     | Exclua o modelo primeiro                                                                    |
| `a template with this name already exists`                                                               | Use outro nome                                                                              |
| `no device that holds the snapshot has a live agent channel`                                             | O dispositivo que contém o snapshot está offline                                            |
| `invalid resources.disk_gib: must be at least the snapshot's disk size`                                  | Solicite um disco maior                                                                     |

## Acesso {#access}

| Mensagem                                                   | Causa e solução                                                                                                                                 |
| ---------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `not signed in: run 'delino login' or set OWNSAND_API_KEY` | Defina [`OWNSAND_API_KEY`](/pt-BR/guide/ownsand/cli#sign-in)                                                                                    |
| `this command needs an organization`                       | Defina `OWNSAND_ORG` ou use `--org`                                                                                                             |
| `invalid organization_id: must be a canonical UUID v7`     | Copie o ID da organização em **Configurações**. O nome da organização não funciona                                                              |
| `unauthenticated: invalid API key`                         | A chave está incorreta ou foi revogada. O OwnSand revoga uma chave pessoal quando o titular sai da organização                                  |
| `not_found: organization not found`                        | A chave pertence a uma organização diferente da especificada em `OWNSAND_ORG`, ou o titular de uma chave pessoal não tem mais acesso ao OwnSand |
| `permission_denied: API keys cannot perform this action`   | O comando exige um usuário conectado. Use o console                                                                                             |
| `rate limit exceeded`                                      | Há muitas solicitações inválidas ou enviadas em rápida sucessão. Aguarde e verifique a chave                                                    |

## Faturamento {#billing}

| Mensagem                   | Causa                                                                                                                                  | Efeito                                                                                                                                                                                 |
| -------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `billing account required` | Nenhuma conta de faturamento está vinculada                                                                                            | Você não pode criar nem retomar sandboxes, criar pools pré-aquecidos nem aumentar sua contagem alvo, criar snapshots, modelos ou tokens, exportar snapshots nem adicionar dispositivos |
| `billing blocked`          | A assinatura não está ativa ou o saldo é igual ou inferior a 0                                                                         | O mesmo efeito                                                                                                                                                                         |
| `billing suspended`        | Uma dessas condições persistiu por 3 dias, ou uma conta de faturamento foi desvinculada menos de 30 dias após a desvinculação anterior | O OwnSand também pausa os sandboxes em execução e rejeita comandos e operações com arquivos                                                                                            |

No [Delino Accounts](https://accounts.delino.io), vincule a organização ou renove a assinatura e recarregue o crédito. O OwnSand detecta a alteração após cerca de um minuto. Em seguida, retoma os sandboxes que pausou, desde que não tenham atingido o TTL máximo. Leituras e exclusões sempre funcionam. Não repita uma solicitação rejeitada antes de regularizar o faturamento.

`delino ownsand billing status` mostra o estado atual.

## Obter ajuda

Se não conseguir resolver o problema, abra uma issue no [repositório do GitHub](https://github.com/delinoio/mono/issues). Inclua as versões do agente e do sistema operacional, a mensagem e o ID do sandbox ou do dispositivo. Não inclua chaves de API nem tokens de registro.
