# Dispositivos macOS

Um Mac executa sandboxes Linux e macOS com o framework Virtualization da Apple.

## Requisitos

| Item            | Requisito                                                                                         |
| --------------- | ------------------------------------------------------------------------------------------------- |
| Mac             | Chip da Apple. Não há agente para Macs com processador Intel                                      |
| Sistema do host | macOS 15 ou posterior                                                                             |
| Permissões      | Uma conta de administrador. O serviço é executado como root                                       |
| Disco           | Espaço para as imagens base e para os discos de todos os sandboxes                                |
| Rede            | Conexões de saída para os hosts da [tabela de firewall](/pt-BR/guide/ownsand/networking#firewall) |

Você não precisa do Firecracker nem de outro hipervisor.

## Instalar o agente

Você pode instalar o pacote assinado do macOS (`ownsand-agent-darwin-arm64.pkg`) ou o binário independente (`ownsand-agent-darwin-arm64`) na [versão mais recente do agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).

### Instalar com o pacote do macOS

1. Siga a [etapa 1](/pt-BR/guide/ownsand/quickstart#create-an-organization) e a [etapa 2](/pt-BR/guide/ownsand/quickstart#link-billing) do guia de início rápido para selecionar sua organização e vincular uma conta de faturamento.
2. Baixe `ownsand-agent-darwin-arm64.pkg` e abra-o no volume de inicialização com login feito em uma conta de administrador. O instalador coloca o agente em `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` e configura o serviço `launchd` (`/Library/LaunchDaemons/io.delino.ownsand-agent.plist`). Ele não adiciona `ownsand-agent` ao `PATH` nem registra o Mac; o registro, os sandboxes, as imagens e os snapshots existentes permanecem intactos ao reinstalar ou reparar com a mesma versão ou uma mais recente.
3. Registre o Mac com `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent enroll`.
4. Instale pelo menos uma imagem base das próximas seções. Como o pacote não adiciona `ownsand-agent` ao `PATH`, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` em vez de `ownsand-agent` ao executar os comandos `image install`, `version`, `image build` e `status` abaixo.
5. Verifique o dispositivo com `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status`, depois abra **Dispositivos** no console, selecione o Mac e defina os limites dele.

Para remover posteriormente uma instalação feita por pacote, execute `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` como administrador (`sudo /Library/PrivilegedHelperTools/io.delino.ownsand-uninstall`).

### Instalar o binário independente

1. Siga a [etapa 1](/pt-BR/guide/ownsand/quickstart#create-an-organization) e a [etapa 2](/pt-BR/guide/ownsand/quickstart#link-billing) do guia de início rápido para selecionar sua organização e vincular uma conta de faturamento.
2. Baixe `ownsand-agent-darwin-arm64` e `SHA256SUMS` da [versão mais recente do agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Verifique o arquivo e instale-o:

   ```sh
   grep ' ownsand-agent-darwin-arm64$' SHA256SUMS | shasum -a 256 -c
   sudo mkdir -p /usr/local/bin
   sudo install -m 0755 ownsand-agent-darwin-arm64 /usr/local/bin/ownsand-agent
   ```

   O primeiro comando exibe `ownsand-agent-darwin-arm64: OK`. O arquivo tem uma assinatura Developer ID e foi notarizado pela Apple. Não o assine novamente, pois a assinatura contém a permissão para iniciar máquinas virtuais.

4. Execute este comando e mantenha o terminal aberto. Abra o link no celular ou no computador em até 10 minutos. Entre na sua conta, selecione a organização, confira o nome do Mac e insira o código exibido no terminal para aprovar o registro:

   ```sh
   sudo ownsand-agent enroll
   ```

5. Instale pelo menos uma das imagens base descritas nas próximas seções.
6. Instale e inicie o serviço:

   ```sh
   sudo ownsand-agent service install
   sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist
   ```

7. Verifique o dispositivo com `sudo ownsand-agent status`. O estado da conexão é `connected`.
8. No console, abra **Dispositivos**, selecione o Mac e defina os limites dele.

## Adicionar a imagem base do Linux

Para usar a [imagem fornecida pela Delino](/pt-BR/guide/ownsand/base-images#download-the-linux-image), execute `sudo ownsand-agent image install` (ou `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent image install` para o pacote do macOS) e pule as duas etapas abaixo. Se preferir criar uma imagem pequena:

1. Neste Mac ou em outro computador, crie uma imagem `arm64`. Para criar a imagem, você precisa do Git, do Go 1.26.1 ou posterior e do Docker.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh arm64 "$HOME/ownsand-image"
   ```

2. Copie a imagem para o diretório de estado:

   ```sh
   sudo install -d -m 0700 "/Library/Application Support/ownsand-agent/images/linux"
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" "/Library/Application Support/ownsand-agent/images/linux/"
   ```

Para usar uma distribuição Linux completa, crie uma [imagem Linux maior](/pt-BR/guide/ownsand/larger-linux-image).

## Adicionar a imagem base do macOS {#macos-base-image}

O agente instala o macOS em uma nova imagem de disco. Se você não fornecer uma imagem de restauração, o agente baixará da Apple a versão mais recente do macOS compatível com este Mac. Sua organização é responsável por cumprir os termos de licença do macOS.

Se você instalou o pacote do macOS, use `/Library/PrivilegedHelperTools/io.delino.ownsand-agent` em vez de `ownsand-agent` nos comandos `version` e `image build` abaixo.

1. Compile o programa auxiliar do sistema convidado a partir do código-fonte da versão do seu agente. O agente instala o programa na imagem. Esta etapa requer o Git e o Go 1.26.1 ou posterior.

   ```sh
   git clone --depth 1 --branch "ownsand-agent@$(ownsand-agent version)" https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   go build -o ../ownsand-guest ./cmds/ownsand-guest
   cd ..
   ```

2. Crie a imagem:

   ```sh
   sudo ownsand-agent image build --guest-binary ./ownsand-guest
   ```

Durante a criação, o progresso é exibido em linhas JSON. Ao final, o comando exibe `Built the macOS base image`. O agente em execução informa o OwnSand sobre a nova imagem. Não é necessário reiniciá-lo.

| Opção            | Padrão                                                          | Significado                                          |
| ---------------- | --------------------------------------------------------------- | ---------------------------------------------------- |
| `--os`           | `macos` em um Mac                                               | Sistema operacional convidado                        |
| `--ipsw`         | Baixar da Apple a versão compatível mais recente                | Arquivo de imagem de restauração                     |
| `--guest-binary` | `ownsand-guest` no mesmo diretório do agente e depois no `PATH` | Programa auxiliar do sistema convidado macOS `arm64` |
| `--disk-gib`     | `64`                                                            | Tamanho do disco da imagem                           |
| `--cpus`         | `4`                                                             | vCPUs da máquina virtual usada para criar a imagem   |
| `--memory-mib`   | `8192`, limitado à metade da memória do host                    | Memória da máquina virtual usada para criar a imagem |

Um sandbox macOS precisa de um disco pelo menos tão grande quanto o disco da imagem. Com a configuração padrão, crie sandboxes macOS com pelo menos 64 GiB de disco. A imagem de restauração também pode exigir um número mínimo de vCPUs e uma quantidade mínima de memória.

Um sandbox macOS executa comandos como root e não tem uma conta de usuário para login. O processo de criação da imagem desativa o modo de repouso, a indexação do Spotlight e as verificações automáticas de atualizações do macOS. Não é possível atualizar o macOS no sistema convidado. Para obter uma nova versão, crie a imagem novamente.

## Serviço {#service}

| Tarefa                       | Comando                                                                                                                      |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Iniciar                      | `sudo launchctl bootstrap system /Library/LaunchDaemons/io.delino.ownsand-agent.plist`                                       |
| Parar                        | `sudo launchctl bootout system/io.delino.ownsand-agent`                                                                      |
| Reiniciar                    | `sudo launchctl kickstart -k system/io.delino.ownsand-agent`                                                                 |
| Ler o log                    | `sudo tail -f /Library/Logs/ownsand-agent.log`                                                                               |
| Consultar o estado do agente | `sudo ownsand-agent status` (ou `sudo /Library/PrivilegedHelperTools/io.delino.ownsand-agent status` para o pacote do macOS) |

O serviço é iniciado quando o Mac é ligado, antes que um usuário faça login. Configure o Mac para que ele não entre em repouso. Um Mac em repouso fica offline.

**Aviso:** Por padrão, parar ou reiniciar o serviço encerra todos os sandboxes do Mac, inclusive os [sandboxes pausados](/pt-BR/guide/ownsand/sandboxes#pause). Antes de realizar uma manutenção programada, [drene o dispositivo](/pt-BR/guide/ownsand/manage-devices#drain).

## Limites

- Um Mac pode ter no máximo dois sandboxes macOS ao mesmo tempo. Os sandboxes pausados entram nessa contagem, mas os sandboxes Linux não.
- O agente conecta os sandboxes à rede com seu próprio programa de rede. Ele não cria interfaces nem regras de firewall no Mac.
- Um snapshot do macOS só pode ser executado em um Mac compatível com o modelo de hardware do snapshot.

## Próximas etapas

- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, atualizações e remoção.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): manter um disco macOS preparado.
