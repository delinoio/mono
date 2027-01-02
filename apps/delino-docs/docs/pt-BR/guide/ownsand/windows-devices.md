# Dispositivos Windows

Um dispositivo Windows executa sandboxes Linux e Windows com o Hyper-V.

## Requisitos

| Item        | Requisito                                                                                                        |
| ----------- | ---------------------------------------------------------------------------------------------------------------- |
| Windows     | Windows Server ou Windows 11 Pro, Enterprise ou Education. O Windows 11 Home não tem Hyper-V                     |
| Processador | x64 ou Arm64 (`amd64` ou `arm64`). Os sandboxes Windows e a criação da imagem do Windows exigem x64              |
| Hyper-V     | Habilitado                                                                                                       |
| Permissões  | Um prompt com privilégios de administrador para todos os comandos do agente. O serviço é executado como `SYSTEM` |
| Rede        | Conexões de saída para os hosts da [tabela de firewall](/pt-BR/guide/ownsand/networking#firewall)                |

Para habilitar o Hyper-V, abra o PowerShell como administrador, execute o comando correspondente à sua edição e reinicie o computador.

No Windows 11:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

No Windows Server:

```powershell
Install-WindowsFeature -Name Hyper-V -IncludeManagementTools -Restart
```

## Instalar o agente

Execute todas as etapas no PowerShell como administrador.

1. Siga a [etapa 1](/pt-BR/guide/ownsand/quickstart#create-an-organization) e a [etapa 2](/pt-BR/guide/ownsand/quickstart#link-billing) do guia de início rápido para selecionar sua organização e vincular uma conta de faturamento.
2. Baixe `ownsand-agent-windows-amd64.exe` (ou `ownsand-agent-windows-arm64.exe` no Windows em Arm) e `SHA256SUMS` da [versão mais recente do agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true).
3. Compare o hash com a entrada em `SHA256SUMS`. No Windows em Arm, substitua `ownsand-agent-windows-amd64.exe` por `ownsand-agent-windows-arm64.exe` nesta etapa e na próxima:

   ```powershell
   (Get-FileHash .\ownsand-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String -Path .\SHA256SUMS -Pattern 'ownsand-agent-windows-amd64.exe'
   ```

4. Renomeie o arquivo e mova-o para uma pasta que somente administradores possam modificar. As próximas etapas usam `ownsand-agent.exe` na pasta atual.

   ```powershell
   Rename-Item .\ownsand-agent-windows-amd64.exe ownsand-agent.exe
   ```

5. Execute este comando e mantenha o terminal aberto. Abra o link no celular ou no computador em até 10 minutos. Entre, selecione a organização, confira o nome do dispositivo e insira o código exibido no terminal para aprovar o registro:

   ```powershell
   .\ownsand-agent.exe enroll
   ```

6. Instale pelo menos uma das imagens base das próximas seções.
7. Instale e inicie o serviço:

   ```powershell
   .\ownsand-agent.exe service install
   sc.exe start ownsand-agent
   ```

8. Verifique o dispositivo com `.\ownsand-agent.exe status`. O estado da conexão é `connected` e o resultado da verificação `hyper-v` é `passed`.
9. No console, abra **Dispositivos**, selecione o dispositivo e defina seus limites.

O comando `service install` instala o inicializador de recuperação (`ownsand-service.exe`) e uma cópia com versão do agente em `C:\Program Files\OwnSand Agent`. O serviço inicia o inicializador, e as atualizações substituem a carga do agente.

## Adicionar a imagem base do Linux

Para usar a [imagem fornecida pela Delino](/pt-BR/guide/ownsand/base-images#download-the-linux-image), execute `.\ownsand-agent.exe image install` e vá para a seção [Imagem base do Windows](#windows-base-image) se precisar dela.

Você também pode criar uma imagem pequena com um script de shell. Execute-o no Linux, em um Mac ou no WSL com o Docker e use a arquitetura `amd64` (ou `arm64` no Windows em Arm):

```sh
git clone https://github.com/delinoio/mono.git
cd mono
cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
```

Em seguida, copie `vmlinux` e `rootfs.ext4` para o dispositivo. No PowerShell como administrador, acesse a pasta com os dois arquivos e execute:

```powershell
$images = "$env:ProgramData\ownsand-agent\images\linux"
New-Item -ItemType Directory -Force $images | Out-Null
Copy-Item .\vmlinux, .\rootfs.ext4 $images
```

Registre o dispositivo antes de criar essa pasta, pois o registro cria o diretório de estado com as permissões de acesso corretas.

Para usar uma distribuição Linux completa, crie uma [imagem maior do Linux](/pt-BR/guide/ownsand/larger-linux-image).

## Adicionar a imagem base do Windows {#windows-base-image}

O agente cria a imagem a partir de um arquivo ISO de instalação do Windows para x64. Você deve fornecer o arquivo ISO. Sua organização é responsável pelo cumprimento dos termos de licença do Windows. A Delino não fornece um arquivo ISO nem uma chave de produto.

1. Em um computador com Git e Go 1.26.1 ou posterior, compile o utilitário auxiliar do sistema convidado a partir do código-fonte da sua versão do agente. Em um shell `bash`:

   ```bash
   git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
   cd ownsand-source
   GOOS=windows GOARCH=amd64 go build -o ../ownsand-guest.exe ./cmds/ownsand-guest
   ```

2. Copie `ownsand-guest.exe` para a pasta do agente.
3. Crie a imagem:

   ```powershell
   .\ownsand-agent.exe image build --iso C:\iso\windows.iso --edition 2 --guest-binary .\ownsand-guest.exe
   ```

Ao terminar, o comando exibe `Built the Windows base image`. O agente em execução informa ao OwnSand que há uma nova imagem. Não é necessário reiniciá-lo.

| Opção            | Padrão                                                   | Significado                                          |
| ---------------- | -------------------------------------------------------- | ---------------------------------------------------- |
| `--os`           | `windows` em um dispositivo Windows                      | Sistema operacional convidado                        |
| `--iso`          | Nenhum, obrigatório                                      | Arquivo ISO de instalação                            |
| `--edition`      | `1`                                                      | Índice ou nome da edição do Windows no arquivo ISO   |
| `--guest-binary` | `ownsand-guest.exe` na pasta do agente, depois no `PATH` | Utilitário auxiliar do sistema convidado Windows x64 |
| `--disk-gib`     | `32`, no mínimo `16`                                     | Tamanho do disco da imagem                           |
| `--cpus`         | `2`                                                      | vCPUs da máquina virtual usada para criar a imagem   |
| `--memory-mib`   | `4096`                                                   | Memória da máquina virtual usada para criar a imagem |

Um arquivo ISO pode conter várias edições, por exemplo, uma com área de trabalho e outra sem. Para listar os índices, monte o arquivo ISO e execute este comando com a letra da unidade correspondente:

```powershell
Get-WindowsImage -ImagePath D:\sources\install.wim
```

Um sandbox Windows executa comandos como `LocalSystem`. Um sandbox criado a partir de uma imagem de uma edição cliente do Windows precisa de pelo menos 2 vCPUs e 4096 MiB de memória.

**Aviso:** os sandboxes Windows não têm acesso à rede nesta versão. No console, o formulário **Criar um sandbox** seleciona **Sem rede** para a imagem base do Windows e para snapshots do Windows. Para um modelo de um sandbox Windows, selecione **Sem rede** você mesmo. Na CLI, use `--network none`. O OwnSand rejeita sandboxes Windows com acesso de saída à rede.

## Serviço {#service}

| Tarefa                 | Comando                                                      |
| ---------------------- | ------------------------------------------------------------ |
| Iniciar                | `sc.exe start ownsand-agent`                                 |
| Parar                  | `sc.exe stop ownsand-agent`                                  |
| Ler o log              | `Get-Content -Wait $env:ProgramData\ownsand-agent\agent.log` |
| Ler o estado do agente | `.\ownsand-agent.exe status`                                 |

O serviço é iniciado com o Windows e reiniciado 5 segundos após uma falha. Se não conseguir abrir o próprio log, o serviço registra um erro no log de eventos de Aplicativo do Windows com a origem `ownsand-agent`.

**Aviso:** por padrão, parar ou reiniciar o serviço encerra todos os sandboxes do dispositivo, inclusive os [sandboxes pausados](/pt-BR/guide/ownsand/sandboxes#pause). Antes de uma manutenção planejada, [drene o dispositivo](/pt-BR/guide/ownsand/manage-devices#drain).

## Limites

- O disco de um sandbox Linux pode ter no máximo 2040 GiB.
- O Hyper-V exige que o tamanho da memória em MiB seja um número par. Se você solicitar um tamanho de memória ímpar, o OwnSand contabilizará 1 MiB a mais no limite do dispositivo.
- Os snapshots de sandboxes em dispositivos Windows contêm apenas o disco, não a memória.

## Próximas etapas

- [Gerenciar dispositivos](/pt-BR/guide/ownsand/manage-devices): limites, atualizações e remoção.
- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): preservar um disco já preparado.
