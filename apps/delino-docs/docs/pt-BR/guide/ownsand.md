# OwnSand

O OwnSand transforma os dispositivos da sua equipe em uma nuvem privada de sandboxes. Pessoas e programas criam, usam e excluem sandboxes isolados nesses dispositivos.

## Como o OwnSand funciona

- Um **dispositivo** é uma máquina que executa o agente de dispositivo do OwnSand. Ele pertence a uma única organização.
- Um **sandbox** é uma máquina virtual em um dispositivo. Ele permanece nesse dispositivo até terminar.
- Cada sandbox tem um limite de inatividade e uma duração máxima de até 7 dias. O OwnSand exclui o sandbox quando ele atinge um desses limites.
- Um **snapshot** salva o estado de um sandbox. Um **modelo** dá um nome a um snapshot, para que você possa criar sandboxes a partir dele.

## Dispositivos compatíveis

| Dispositivo | Sandboxes      | Requisitos                                                                          |
| ----------- | -------------- | ----------------------------------------------------------------------------------- |
| Linux       | Linux          | `amd64` ou `arm64` com acesso a `/dev/kvm`                                          |
| macOS       | Linux, macOS   | Apple silicon                                                                       |
| Windows     | Linux, Windows | Windows Server ou Windows 11 Pro, Enterprise ou Education, com o Hyper-V habilitado |

- Um sandbox tem a mesma arquitetura de processador do dispositivo.
- Um Mac executa no máximo dois sandboxes macOS ao mesmo tempo.
- Os sandboxes Windows não têm acesso à rede nesta versão.

## Configurar uma organização

1. Entre no [console do OwnSand](https://ownsand.delino.io) e crie uma organização.
2. Prepare uma [conta de faturamento](/pt-BR/guide/accounts-billing) com uma assinatura ativa e crédito.
3. No console, abra **Configurações** e depois **Faturamento e uso**. Vincule a conta de faturamento. Somente o proprietário da organização pode vinculá-la.

## Adicionar um dispositivo Linux

1. Instale o [Firecracker](https://github.com/firecracker-microvm/firecracker/releases) `v1.17.0` e verifique se `firecracker`, `ip` e `nft` estão no `PATH` do sistema.
2. Baixe o [agente de dispositivo](https://github.com/delinoio/mono/releases?q=ownsand-agent&expanded=true) para sua arquitetura e instale-o:

   ```sh
   sudo install -m 0755 ownsand-agent-linux-amd64 /usr/local/bin/ownsand-agent
   ```

3. Compile a imagem base do Linux. A compilação precisa de Git, Go e Docker. Para um dispositivo `arm64`, use `arm64` no comando de compilação.

   ```sh
   git clone https://github.com/delinoio/mono.git
   cd mono
   cmds/ownsand-agent/images/linux/build-image.sh amd64 "$HOME/ownsand-image"
   ```

4. No console, abra **Tokens de registro** e selecione **Criar token**. Um token adiciona um dispositivo e expira em até 24 horas.
5. Registre o dispositivo. Cole o token quando o comando aguardar a entrada e pressione Enter.

   ```sh
   sudo ownsand-agent enroll
   ```

6. Instale a imagem base e inicie o serviço:

   ```sh
   sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
   sudo install -m 0600 "$HOME/ownsand-image/vmlinux" "$HOME/ownsand-image/rootfs.ext4" /var/lib/ownsand-agent/images/linux/
   sudo ownsand-agent service install
   sudo systemctl daemon-reload
   sudo systemctl enable --now ownsand-agent
   ```

7. No console, abra **Dispositivos**, selecione o dispositivo e defina os limites dele. Um dispositivo novo não executa sandboxes até que um administrador defina os limites.

Para verificar o dispositivo, execute `sudo ownsand-agent status`.

A imagem base do Linux da etapa 3 contém apenas um shell e os comandos básicos do BusyBox. Ela não tem Bash, gerenciador de pacotes nem bibliotecas compartilhadas. Para executar outros programas, substitua `rootfs.ext4` por uma imagem ext4 de uma distribuição Linux que tenha o auxiliar `ownsand-guest` como `/sbin/init`. O Delino não fornece uma imagem desse tipo.

No macOS e no Windows, você também compila a imagem base do macOS ou do Windows no dispositivo, com `ownsand-agent image build`. Sua organização é responsável pelos termos de licença desses sistemas operacionais.

## Criar um sandbox

Você pode criar um sandbox no console. Para usar a [CLI do OwnSand](https://github.com/delinoio/mono/releases?q=ownsand-cli&expanded=true), primeiro crie uma chave em **Chaves de API** no console. Depois, forneça a chave à CLI:

```bash
read -rs -p 'API key: ' OWNSAND_API_KEY
export OWNSAND_API_KEY
export OWNSAND_ORG=<organization-id>
```

Crie um sandbox. A memória é indicada em MiB, e o disco, em GiB.

```sh
ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 8h
```

Use o ID do sandbox mostrado na saída para copiar um arquivo, executar um comando e excluir o sandbox:

```sh
ownsand file write <sandbox-id> /tmp/notes.txt --from notes.txt
ownsand sandbox exec <sandbox-id> -- cat /tmp/notes.txt
ownsand sandbox delete <sandbox-id>
```

Por padrão, um sandbox pode se conectar à internet, mas não ao dispositivo nem à rede local dele. Para remover todo o acesso à rede, adicione `--network none`.

## Próximas etapas

- [Contas e faturamento](/pt-BR/guide/accounts-billing) lista os preços do OwnSand.
- O [SandRun](/pt-BR/guide/sandrun) executa jobs de CI e agentes de programação nos mesmos dispositivos.
