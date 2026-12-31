# Imagens Linux maiores

A imagem base pequena do Linux não tem gerenciador de pacotes nem bibliotecas compartilhadas. Esta página mostra como criar um sistema de arquivos raiz a partir de uma distribuição Linux, com os pacotes que você selecionar, e instalá-lo em um dispositivo. O [SandRun](/pt-BR/guide/sandrun) precisa de uma imagem desse tipo.

Você cria apenas o arquivo `rootfs.ext4`. O kernel continua sendo o `vmlinux` que o dispositivo já tem.

## Requisitos da imagem

- Um sistema de arquivos ext4 em um único arquivo, sem tabela de partições.
- O auxiliar do OwnSand para o sistema convidado como `/sbin/init`. O OwnSand usa esse auxiliar para executar comandos e copiar arquivos. Ele é um executável estático do Linux, por isso funciona em qualquer distribuição.
- A mesma arquitetura do dispositivo: `amd64` ou `arm64`.
- `/etc/resolv.conf` como arquivo comum, não como link simbólico. O auxiliar do sistema convidado grava o servidor de nomes nesse arquivo a cada inicialização.
- Uma entrada para `localhost` em `/etc/hosts`.

O exemplo desta página atende a todos esses requisitos e não precisa de acesso root no seu computador.

## Antes de começar

Você precisa do Git, do Docker e do Go 1.26.1 ou posterior. Se o dispositivo ainda não tiver uma imagem Linux, primeiro [baixe ou crie uma](/pt-BR/guide/ownsand/base-images#linux-image). Você precisa do arquivo `vmlinux` dessa imagem.

Os comandos usam `amd64`. Para um dispositivo `arm64`, substitua `amd64` por `arm64` em cada comando.

## 1. Compile o auxiliar do sistema convidado {#build-the-guest-helper}

Use o código-fonte da versão do agente que está em execução no dispositivo. O comando `ownsand-agent version` exibe essa versão.

```sh
git clone --depth 1 --branch ownsand-agent@<agent-version> https://github.com/delinoio/mono.git ownsand-source
mkdir ownsand-rootfs
cd ownsand-source
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ../ownsand-rootfs/ownsand-guest ./cmds/ownsand-guest
cp cmds/ownsand-guest/LICENSE ../ownsand-rootfs/LICENSE
cd ../ownsand-rootfs
```

`CGO_ENABLED=0` torna o executável estático. O auxiliar do sistema convidado usa a Functional Source License, e o arquivo de licença deve permanecer na imagem.

## 2. Escreva o Dockerfile {#write-the-dockerfile}

Salve este arquivo como `Dockerfile` no diretório `ownsand-rootfs`. Altere a lista de pacotes de acordo com as suas necessidades.

```dockerfile
FROM debian:trixie AS rootfs
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash build-essential ca-certificates curl git jq openssh-client \
    python3 tar unzip wget xz-utils zstd \
  && rm -rf /var/lib/apt/lists/*
COPY ownsand-guest /usr/sbin/ownsand-guest
COPY LICENSE /usr/share/licenses/ownsand-guest/LICENSE
RUN ln -sf ownsand-guest /usr/sbin/init && mkdir -p /var/lib/ownsand-guest

FROM debian:trixie AS image
ARG IMAGE_SIZE=4G
RUN apt-get update && apt-get install -y --no-install-recommends e2fsprogs
COPY --from=rootfs / /rootfs
RUN printf '127.0.0.1 localhost sandbox\n::1 localhost\n' > /rootfs/etc/hosts \
  && rm -f /rootfs/etc/resolv.conf && : > /rootfs/etc/resolv.conf \
  && truncate -s "$IMAGE_SIZE" /rootfs.ext4 \
  && mkfs.ext4 -q -F -L ownsand-root -d /rootfs /rootfs.ext4

FROM scratch
COPY --from=image /rootfs.ext4 /
```

A primeira etapa define o conteúdo da imagem. A segunda coloca esse conteúdo em um sistema de arquivos ext4. A última contém apenas o resultado.

Para usar outra distribuição, altere a primeira etapa. No Debian, no Ubuntu e no Fedora, `/sbin` é um link para `/usr/sbin`, portanto `/usr/sbin/init` também é `/sbin/init`. Em uma distribuição em que `/sbin` é um diretório separado, crie o link `/sbin/init` em vez disso.

## 3. Crie a imagem {#build-the-image}

```sh
docker build --platform linux/amd64 --output type=local,dest=out .
```

O resultado é `out/rootfs.ext4`. Se o `mkfs.ext4` exibir `Could not allocate block`, não há espaço suficiente para o conteúdo. Defina um tamanho maior:

```sh
docker build --platform linux/amd64 --build-arg IMAGE_SIZE=8G --output type=local,dest=out .
```

`IMAGE_SIZE` também define o tamanho mínimo do disco de um sandbox criado a partir dessa imagem, portanto use um valor baixo. O sistema de arquivos de cada sandbox se expande até atingir o tamanho de disco que você solicitar.

## 4. Instale a imagem no dispositivo {#install-the-image}

Copie `out/rootfs.ext4` para o dispositivo e instale-o. Os caminhos para macOS e Windows estão em [Imagens base](/pt-BR/guide/ownsand/base-images#linux-image).

Em um dispositivo Linux:

```sh
sudo install -d -m 0700 /var/lib/ownsand-agent/images/linux
sudo install -m 0600 rootfs.ext4 /var/lib/ownsand-agent/images/linux/rootfs.ext4.new
sudo mv /var/lib/ownsand-agent/images/linux/rootfs.ext4.new /var/lib/ownsand-agent/images/linux/rootfs.ext4
```

Não é necessário reiniciar o agente. Os novos sandboxes usam a nova imagem.

## 5. Teste a imagem {#test-the-image}

Crie um sandbox com um disco de tamanho igual ou superior ao da imagem. O valor de `--disk` é expresso em GiB.

```sh
delino ownsand sandbox create --image linux --vcpu 2 --memory 2048 --disk 10 --idle-ttl 30m --max-ttl 2h
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'head -2 /etc/os-release; df -h /; git --version'
```

A saída mostra o nome da distribuição, um sistema de arquivos raiz de cerca de 10 GiB e a versão do Git. Para verificar a rede e o gerenciador de pacotes:

```sh
delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y --no-install-recommends file'
```

Se o sandbox terminar no estado `failed`, consulte [Solução de problemas](/pt-BR/guide/ownsand/troubleshooting#create-failed).

## Diferenças em relação a um sistema instalado

- O `systemd` não é executado. Comandos como `systemctl` falham, e os pacotes não iniciam seus serviços. Para iniciar um serviço, use o comando próprio dele.
- O valor de `HOME` é `/root`. Um auxiliar convidado da versão 0.4.3 do agente ou de uma anterior define esse valor como `/`. Com um auxiliar desses, use `--env HOME=/root` se um programa precisar do diretório pessoal do usuário root.
- Os comandos são executados como `root`. Para executar um programa como outro usuário, crie o usuário no Dockerfile e use um comando como `runuser`.
- O kernel continua o mesmo de antes e não tem módulos. O Docker, os sistemas de arquivos FUSE e os programas de VPN que precisam de um módulo do kernel não funcionam.
- O diretório `/tmp` fica na memória e pode ocupar no máximo metade da memória do sandbox. Para arquivos temporários grandes, defina `TMPDIR` como um diretório no disco, por exemplo, `/var/tmp`.

## Adicione ferramentas posteriormente

Há duas maneiras de adicionar ferramentas:

- **Altere o Dockerfile** e instale a nova imagem. Use esse método para ferramentas necessárias em todos os sandboxes. Você pode repetir o processo de criação da imagem.
- **Crie um modelo.** Crie um sandbox, instale as ferramentas com `delino ownsand sandbox exec`, tire um snapshot e crie um [modelo](/pt-BR/guide/ownsand/snapshots-and-templates). Não é necessário ter acesso ao dispositivo para isso.

## Próximas etapas

- [Snapshots e modelos](/pt-BR/guide/ownsand/snapshots-and-templates): inicie sandboxes com as suas ferramentas já instaladas.
- [SandRun](/pt-BR/guide/sandrun): use a imagem ou um modelo para trabalhos do GitHub Actions e sessões de desenvolvimento.
