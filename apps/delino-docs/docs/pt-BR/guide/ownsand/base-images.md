# Imagens base

Uma imagem base é o disco a partir do qual um novo sandbox é iniciado. Cada dispositivo tem, no máximo, uma imagem base do Linux, uma do macOS e uma do Windows. A Delino fornece uma imagem Linux assinada, que `ownsand-agent image install` baixa. Você cria as imagens do macOS e do Windows. As imagens ficam no dispositivo, e o OwnSand não copia imagens base de um dispositivo para outro.

## Imagens disponíveis

| Imagem  | Dispositivos          | Origem                                                                                                               | Tamanho mínimo do disco do sandbox |
| ------- | --------------------- | -------------------------------------------------------------------------------------------------------------------- | ---------------------------------- |
| Linux   | Linux, macOS, Windows | `ownsand-agent image install`, um script de compilação no repositório de código-fonte ou sua própria imagem de disco | Tamanho da imagem                  |
| macOS   | macOS                 | [`ownsand-agent image build`](/pt-BR/guide/ownsand/macos-devices#macos-base-image)                                   | 64 GiB por padrão                  |
| Windows | Windows (x64)         | [`ownsand-agent image build`](/pt-BR/guide/ownsand/windows-devices#windows-base-image)                               | 32 GiB por padrão                  |

Quando você cria um sandbox, o OwnSand copia a imagem para um disco do tamanho solicitado, e o sistema de arquivos do sandbox se expande até esse tamanho. O disco de um sandbox não pode ser menor que a imagem.

## A imagem do Linux {#linux-image}

A imagem do Linux tem dois arquivos:

- `vmlinux` é um kernel Linux não compactado para o processador do dispositivo.
- `rootfs.ext4` é uma imagem de disco com um único sistema de arquivos ext4 e sem tabela de partições. O arquivo `/sbin/init` é o auxiliar do OwnSand no sistema convidado.

O agente lê esses arquivos nos diretórios abaixo. Para usar outros caminhos, defina as variáveis `OWNSAND_AGENT_LINUX_KERNEL` e `OWNSAND_AGENT_LINUX_ROOTFS`.

| Dispositivo | Diretório                                                  |
| ----------- | ---------------------------------------------------------- |
| Linux       | `/var/lib/ownsand-agent/images/linux/`                     |
| macOS       | `/Library/Application Support/ownsand-agent/images/linux/` |
| Windows     | `C:\ProgramData\ownsand-agent\images\linux\`               |

### Baixar a imagem {#download-the-linux-image}

No dispositivo, execute este comando. No Windows, execute `.\ownsand-agent.exe image install` no PowerShell como administrador.

```sh
sudo ownsand-agent image install
```

O agente baixa a imagem para o processador do dispositivo, verifica-a e exibe `Linux base image ready`. Se o dispositivo já tiver uma imagem Linux, `ownsand-agent image install` a mantém e não a atualiza no local. Para atualizar uma imagem mais antiga (por exemplo, para obter suporte ao congelamento do sistema de arquivos convidado em snapshots apenas de disco no Firecracker), substitua ou remova primeiro os arquivos antigos.

A imagem é um sistema Debian com Bash, `apt-get`, Git, `curl` e certificados TLS. Um sandbox criado a partir dela precisa de pelo menos 1 GiB de disco.

### Criar a imagem pequena

O script `build-image.sh` cria os dois arquivos com o Docker. Ele funciona no Linux, no macOS e no WSL.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh <amd64|arm64> <output-directory> [size-in-MiB]
```

- O sistema de arquivos raiz tem 256 MiB por padrão. O terceiro argumento altera o tamanho.
- Use a arquitetura do dispositivo. Você também pode criar a imagem para a outra arquitetura, mas o Docker precisa de emulação, e o processo é mais lento.
- O código-fonte do kernel fica em `~/.cache/ownsand-kernel` e é reutilizado nas compilações seguintes. Para usar outro diretório, defina `OWNSAND_KERNEL_CACHE`.

A imagem pequena contém apenas o BusyBox. Ela não tem Bash, gerenciador de pacotes, bibliotecas compartilhadas nem certificados TLS. Programas que precisam de bibliotecas compartilhadas não são iniciados nessa imagem. Para a maioria das tarefas, use uma [imagem Linux maior](/pt-BR/guide/ownsand/larger-linux-image).

### Características dos sandboxes Linux

O seguinte se aplica a todas as imagens Linux:

- Os comandos são executados como `root`. O auxiliar do sistema convidado é o processo init, portanto o `systemd` e seus serviços não são executados. Inicie os serviços necessários com seu próprio comando.
- O nome do host é `sandbox`.
- Os diretórios `/tmp`, `/run` e `/dev/shm` ficam na memória. Os arquivos nesses diretórios usam a memória do sandbox e não são incluídos nos snapshots do disco.
- A versão do kernel é 6.18. As imagens não têm módulos carregáveis do kernel, portanto o Docker e outros mecanismos de contêineres não funcionam em um sandbox.

## Substituir uma imagem {#replace-an-image}

Uma nova imagem afeta apenas os novos sandboxes. Os sandboxes existentes, os snapshots e os modelos mantêm seus próprios discos.

Para substituir a imagem do Linux em um dispositivo Linux, copie o novo arquivo para o mesmo diretório do antigo e renomeie-o. Assim, um sandbox iniciado nesse mesmo momento nunca lerá um arquivo incompleto.

```sh
sudo install -m 0600 "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Para substituir uma imagem do macOS ou do Windows, execute `ownsand-agent image build` novamente. O agente mantém a imagem antiga até que a nova tenha sido iniciada uma vez e esteja completa. Se a criação falhar, a imagem antiga continuará em uso.

Depois que você adiciona a primeira imagem de um tipo, o agente avisa o OwnSand sem precisar ser reiniciado. Até que essa informação chegue, a criação de um sandbox falha com a mensagem `the device has not built the base image`.

## Usar a mesma imagem em mais dispositivos

O OwnSand seleciona um dispositivo que tenha a imagem base solicitada, mas não compara o conteúdo das imagens. Se os dispositivos tiverem imagens diferentes do Linux, um sandbox poderá ser iniciado com qualquer uma delas.

- Copie os mesmos arquivos `vmlinux` e `rootfs.ext4` para todos os dispositivos com a mesma arquitetura.
- Como alternativa, crie um [modelo](/pt-BR/guide/ownsand/snapshots-and-templates) a partir de um sandbox preparado e exporte o snapshot dele. Outros dispositivos com o mesmo sistema operacional e a mesma arquitetura baixarão o snapshot quando precisarem dele.

## Próximas etapas

- [Imagens Linux maiores](/pt-BR/guide/ownsand/larger-linux-image): crie uma imagem a partir de uma distribuição Linux.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): instale ferramentas em um sandbox e salve o resultado.
