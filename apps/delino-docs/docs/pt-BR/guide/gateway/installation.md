# Instalação

Instale um único executável que contém o servidor, o console web e a ferramenta de linha de comando. Você pode usar um arquivo compactado para Linux, uma imagem de contêiner ou o código-fonte.

Se você tem o Docker, mas não tem um servidor PostgreSQL, use o [Docker Compose](/pt-BR/guide/gateway/docker-compose). Ele cria o banco de dados e a chave de instalação para você.

## Antes de começar

Você precisa de:

- Um host Linux com processador `amd64` ou `arm64` ou um sistema que possa executar contêineres Linux.
- Um banco de dados PostgreSQL de uso exclusivo do gateway e uma função de banco de dados com permissão para criar tabelas nele.
- `openssl` para criar a chave de instalação.

Você não precisa de uma conta Delino.

## Instalar o arquivo compactado para Linux {#archive}

1. Abra a página de [versões do Delino Gateway](https://github.com/delinoio/mono/releases?q=delino-gateway&expanded=true) e selecione uma versão.
2. Baixe `delino-gateway-v<version>-linux-<arch>.tar.gz` para `amd64` ou `arm64` e o arquivo `SHA256SUMS` da mesma versão.
3. Verifique o download:

   ```sh
   sha256sum --check --ignore-missing SHA256SUMS
   ```

4. Extraia o arquivo compactado e instale o executável:

   ```sh
   tar -xzf delino-gateway-v<version>-linux-<arch>.tar.gz
   sudo install -m 0755 delino-gateway /usr/local/bin/delino-gateway
   ```

5. Verifique a instalação. O comando exibe a versão, por exemplo, `Version: v0.2.1`.

   ```sh
   delino-gateway version
   ```

O arquivo compactado também contém `LICENSE`, `NOTICE` e `THIRD_PARTY_NOTICES`. Mantenha esses arquivos se distribuir o executável para outras pessoas.

## Usar a imagem de contêiner

A imagem contém o mesmo executável. O Docker seleciona a arquitetura.

```sh
docker pull ghcr.io/delinoio/mono/delino-gateway:v<version>
docker run --rm ghcr.io/delinoio/mono/delino-gateway:v<version> version
```

- O ponto de entrada é `delino-gateway` e o comando padrão é `serve`.
- O contêiner escuta na porta 8080 de todas as interfaces porque a imagem define `ADDR` como `:8080`.
- O processo é executado com o ID de usuário 65532. Ele não precisa de um volume com permissão de gravação.

Sempre especifique uma versão. Para alterá-la, siga o [procedimento de atualização](/pt-BR/guide/gateway/backup-upgrade#upgrade).

## Compilar a partir do código-fonte {#build}

Use este procedimento em sistemas para os quais não há uma versão publicada, como o macOS. Você precisa do Git, do Go 1.26.1 ou posterior, do Node.js 24 e do pnpm 10.26.2.

```sh
git clone https://github.com/delinoio/mono.git
cd mono
pnpm install --frozen-lockfile
pnpm exec turbo run build --filter=@apps/delino-gateway
go install -tags=gateway_console ./oss/gateway/cmd/delino-gateway
```

Adicione o diretório de executáveis do Go ao seu `PATH`. O comando `go env GOPATH` exibe o diretório pai; os executáveis ficam em `bin`.

Sem `-tags=gateway_console`, o executável contém apenas a API e a ferramenta de linha de comando. A página web retorna o código de status 503 e o texto `This Gateway build includes the API and CLI only.` Um executável compilado a partir do código-fonte informa a versão `dev`.

## Criar a chave de instalação {#master-key}

O gateway criptografa o estado armazenado com uma única chave, a chave de instalação. Crie-a uma vez para cada instalação:

```sh
openssl rand -base64 32
```

Salve o valor em um gerenciador de segredos e forneça-o a todos os processos do gateway por meio de `MASTER_KEY`.

**Aviso:** Se você perder a chave de instalação, ninguém poderá ler o estado armazenado. O gateway não pode substituir a chave de uma instalação existente.

## Criar a conta do proprietário {#bootstrap}

1. Forneça a URL do banco de dados e a chave de instalação como variáveis de ambiente a partir do seu gerenciador de segredos. Para inseri-las manualmente no Bash:

   ```bash
   read -rs -p 'Database URL: ' DATABASE_URL
   read -rs -p 'Installation key: ' MASTER_KEY
   export DATABASE_URL MASTER_KEY
   ```

   A URL do banco de dados tem o formato `postgres://<user>:<password>@<host>:5432/<database>?sslmode=verify-full`. Para um banco de dados no mesmo host sem TLS, use `sslmode=disable`.

2. Crie a conta do proprietário. A senha deve ter de 12 a 1024 bytes.

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" | delino-gateway bootstrap owner@example.org --json >/dev/null
   unset password
   ```

   Se usar a imagem de contêiner, encaminhe a senha para a mesma imagem por meio de um pipe:

   ```bash
   read -rs -p 'Owner password: ' password
   printf '%s\n' "$password" |
     docker run --rm -i -e DATABASE_URL -e MASTER_KEY \
       ghcr.io/delinoio/mono/delino-gateway:v<version> bootstrap owner@example.org --json >/dev/null
   unset password
   ```

O comando cria as tabelas, a conta do proprietário e uma organização, uma equipe e um espaço de trabalho com o nome `Default`. Ele também exibe uma sessão pessoal, que é uma credencial. Os exemplos descartam essa credencial.

Você só pode executar `bootstrap` uma vez por banco de dados. Na segunda tentativa, o comando falha com a mensagem `bootstrap failed. Check installation settings and password requirements. If an owner exists, use login`.

## Iniciar o servidor

```sh
delino-gateway serve
```

Com a imagem de contêiner:

```sh
docker run --rm -p 127.0.0.1:8080:8080 -e DATABASE_URL -e MASTER_KEY \
  ghcr.io/delinoio/mono/delino-gateway:v<version>
```

O servidor grava `gateway started` na saída de erro padrão. Em seguida, abra `http://127.0.0.1:8080`. A página **Entrar no Delino Gateway** será exibida.

Dentro de um contêiner, `localhost` se refere ao próprio contêiner. Use um endereço de banco de dados que o contêiner consiga acessar.

Por padrão, o servidor aceita conexões apenas do mesmo host. Antes de permitir conexões de outros hosts, leia [Implantação](/pt-BR/guide/gateway/deployment).

## Próximas etapas

- O [Guia de início rápido](/pt-BR/guide/gateway/quickstart) mostra como enviar a primeira solicitação.
- A [Referência de configurações](/pt-BR/guide/gateway/settings) lista todas as variáveis de ambiente.
