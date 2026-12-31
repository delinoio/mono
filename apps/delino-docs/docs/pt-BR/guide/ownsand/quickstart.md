# Início rápido

Neste guia, você adiciona um dispositivo Linux, cria um sandbox nele e executa um comando. Para usar outro sistema operacional, siga as etapas 1 e 2 deste guia e depois consulte a página de [dispositivos macOS](/pt-BR/guide/ownsand/macos-devices) ou [dispositivos Windows](/pt-BR/guide/ownsand/windows-devices).

## Antes de começar

Você precisa de:

- Uma máquina Linux com processador `amd64` ou `arm64`, `systemd`, acesso root e virtualização de hardware. Uma máquina virtual na nuvem só funciona se for compatível com a virtualização aninhada.
- Git, Docker e Go 1.26.1 ou posterior para compilar a imagem base. Você pode compilar a imagem em outro computador e copiá-la. Você não precisa dessas ferramentas se [baixar a imagem](/pt-BR/guide/ownsand/base-images#download-the-linux-image) que a Delino fornece.
- Uma conta Delino. Você pode criá-la ao entrar.

Verifique se a máquina tem acesso ao KVM:

```sh
test -r /dev/kvm && test -w /dev/kvm && echo "KVM is available"
```

Execute a verificação como root. Se o comando não exibir nada, habilite a virtualização no firmware da máquina ou nas configurações do hipervisor.

## 1. Selecione sua organização {#create-an-organization}

1. Entre no [Delino Console](https://console.delino.io). Sua organização pessoal é criada automaticamente.
2. Para trabalhar em equipe, selecione **Criar organização** e informe um nome e uma URL. Você será o proprietário.
3. Na sua organização, abra **OwnSand**.
4. Abra **Configurações** e copie o **ID da organização**. Você vai precisar dele mais adiante.

## 2. Vincule uma conta de faturamento {#link-billing}

Uma nova organização fica bloqueada até que tenha uma conta de faturamento. Enquanto ela estiver bloqueada, você não poderá adicionar dispositivos nem criar sandboxes.

1. Prepare uma [conta de faturamento](/pt-BR/guide/accounts-billing) com uma assinatura ativa e saldo disponível.
2. No Delino Accounts, abra **Organizações** na conta de faturamento. Digite o slug da organização e selecione **Vincular serviços**.

A mensagem de bloqueio na parte superior do console desaparece.

## 3. Instale o agente do dispositivo {#install-the-agent}

Siga estas etapas na máquina Linux. No console, **Adicionar dispositivo** na página **Dispositivos** também mostra o link de download e os comandos que instalam e registram o agente.

1. Instale `ip` e `nft`. Na maioria das distribuições, eles estão nos pacotes `iproute2` (ou `iproute`) e `nftables`.
2. Instale o [Firecracker](https://github.com/firecracker-microvm/firecracker/releases/tag/v1.17.0) `v1.17.0`. Em uma máquina `arm64`, substitua `x86_64` por `aarch64`.

   ```sh
   curl -fLO https://github.com/firecracker-microvm/firecracker/releases/download/v1.17.0/firecracker-v1.17.0-x86_64.tgz
   tar -xzf firecracker-v1.17.0-x86_64.tgz
   sudo install -m 0755 release-v1.17.0-x86_64/firecracker-v1.17.0-x86_64 /usr/local/bin/firecracker
   ```

3. Baixe `ownsand-agent-linux-amd64` ou `ownsand-agent-linux-arm64` e o arquivo `SHA256SUMS` da [versão mais recente do agente do dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
4. Verifique o arquivo e instale-o:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

   O primeiro comando exibe `ownsand-agent-linux-amd64: OK`.

## 4. Compile a imagem base {#build-the-base-image}

A Delino também fornece uma imagem Linux assinada com Debian, `apt-get`, Git e `curl`. Para usá-la, pule esta etapa. Na etapa 5, execute `sudo ownsand-agent image install` no lugar dos dois comandos que criam o diretório de imagens e copiam os arquivos.

O processo de compilação baixa e compila um kernel Linux, por isso pode levar bastante tempo em uma máquina com poucos recursos.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Para um dispositivo `arm64`, use `arm64` como primeiro argumento. A última linha da saída começa com `wrote` e lista os arquivos `vmlinux`, `vmlinux.config` e `rootfs.ext4`.

Essa imagem pequena inclui um shell e os comandos básicos do BusyBox, mas não tem gerenciador de pacotes. Ela é suficiente para este guia. Para trabalho real, crie uma [imagem Linux maior](/pt-BR/guide/ownsand/larger-linux-image).

## 5. Registre o dispositivo {#enroll-the-device}

1. Abra um terminal no dispositivo. Você pode usar SSH.
2. Inicie o registro e mantenha o terminal aberto:

   ```sh
   sudo ownsand-agent enroll
   ```

3. Abra o link no celular ou no computador em até 10 minutos. Entre na sua conta, selecione a organização e confira o nome do dispositivo. Insira o código exibido no terminal e aprove o dispositivo. Aprove apenas as solicitações que você iniciou. O comando exibe `Enrolled device <device-id> in organization <organization-id>`.
4. Instale a imagem base e o serviço:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

5. Verifique o dispositivo:

   ```sh
   sudo ownsand-agent status
   ```

   O estado da conexão é `connected`, o campo `base images` exibe `linux` e o resultado de cada verificação é `passed`. Se alguma verificação falhar, consulte [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting#device-checks).

## 6. Defina os limites do dispositivo {#set-the-limits}

A lista de dispositivos exibe **Requer limites** para um novo dispositivo, que ainda não pode executar sandboxes.

1. No console, abra **Dispositivos** e selecione o dispositivo.
2. Em **Limites**, informe o número de vCPUs, a quantidade de memória em MiB e o espaço em disco em GiB que os sandboxes podem usar no total. Reserve parte da capacidade para o sistema operacional do dispositivo.
3. Selecione **Salvar limites**.

## 7. Execute um comando em um sandbox {#run-a-command}

Siga estas etapas no seu próprio computador. Os comandos usam `bash`.

1. Baixe a [CLI do Delino](https://github.com/delinoio/mono/releases?q=delino-cli&expanded=true) para o seu sistema e coloque-a em um diretório do seu `PATH` com o nome `delino`. A página da [ferramenta de linha de comando](/pt-BR/guide/ownsand/cli#install) contém as instruções.
2. No console, abra **Chaves de API**, selecione **Criar chave de API**, insira um nome e selecione **Criar chave**. Copie a chave. O console a exibe apenas uma vez.
3. Informe a chave e o ID da organização à CLI:

   ```bash
   read -rs -p 'API key: ' OWNSAND_API_KEY
   export OWNSAND_API_KEY
   export OWNSAND_ORG=<organization-id>
   ```

4. Crie um sandbox. A memória é especificada em MiB e o espaço em disco, em GiB.

   ```sh
   delino ownsand sandbox create --image linux --vcpu 1 --memory 512 --disk 2 --idle-ttl 30m --max-ttl 2h
   ```

   O comando aguarda até que o sandbox esteja pronto. A saída contém uma linha com `sandbox_id` e a linha `state: SANDBOX_STATE_RUNNING`.

5. Execute um comando:

   ```sh
   delino ownsand sandbox exec <sandbox-id> -- uname -a
   ```

6. Copie um arquivo para o sandbox e leia o conteúdo dele:

   ```sh
   echo 'hello from my computer' | delino ownsand file write <sandbox-id> /root/hello.txt
   delino ownsand file read <sandbox-id> /root/hello.txt
   ```

7. Exclua o sandbox:

   ```sh
   delino ownsand sandbox delete <sandbox-id>
   ```

   O estado é `SANDBOX_STATE_DELETED`.

## Próximas etapas

- [Imagens Linux maiores](/pt-BR/guide/ownsand/larger-linux-image): sandboxes com um gerenciador de pacotes e suas ferramentas.
- [Sandboxes](/pt-BR/guide/ownsand/sandboxes): todas as opções de criação e os limites de tempo.
- [Organizações e acesso](/pt-BR/guide/ownsand/organizations): convide sua equipe.
