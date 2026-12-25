# Distribua seu aplicativo

Seus usuários não precisam saber da existência do `byoa`. Inclua o executável no seu aplicativo como um sidecar do Tauri, adicione os arquivos de licença e decida como o usuário obterá um agente.

## Arquivos para cada plataforma {#files}

Baixe os arquivos da [versão `byoa@0.1.0`](https://github.com/delinoio/mono/releases/tag/byoa%400.1.0). O Tauri precisa de um executável para cada destino de compilação do Rust que você usar. O nome do executável é composto pelo nome do sidecar, um hífen e o destino de compilação.

| Arquivo da versão        | Destino de compilação do Rust | Nome em `src-tauri/binaries/`             |
| ------------------------ | ----------------------------- | ----------------------------------------- |
| `byoa-darwin-arm64`      | `aarch64-apple-darwin`        | `my-app-byoa-aarch64-apple-darwin`        |
| `byoa-darwin-amd64`      | `x86_64-apple-darwin`         | `my-app-byoa-x86_64-apple-darwin`         |
| `byoa-linux-amd64`       | `x86_64-unknown-linux-gnu`    | `my-app-byoa-x86_64-unknown-linux-gnu`    |
| `byoa-linux-arm64`       | `aarch64-unknown-linux-gnu`   | `my-app-byoa-aarch64-unknown-linux-gnu`   |
| `byoa-windows-amd64.exe` | `x86_64-pc-windows-msvc`      | `my-app-byoa-x86_64-pc-windows-msvc.exe`  |
| `byoa-windows-arm64.exe` | `aarch64-pc-windows-msvc`     | `my-app-byoa-aarch64-pc-windows-msvc.exe` |

Use um nome próprio, como `my-app-byoa`, em vez de `byoa`. Os pacotes do Linux instalam o sidecar em `/usr/bin`, onde o nome `byoa` poderia substituir uma instalação independente do comando.

## Baixe os arquivos durante a compilação

Este script baixa o executável para uma plataforma, verifica o arquivo e o coloca no local correto. Ele também baixa os arquivos de licença. Salve-o como `scripts/get-byoa.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

version=0.1.0
name=my-app-byoa
target=${1:-$(rustc --print host-tuple)}

case "$target" in
  aarch64-apple-darwin) file=byoa-darwin-arm64 ;;
  x86_64-apple-darwin) file=byoa-darwin-amd64 ;;
  x86_64-unknown-linux-gnu) file=byoa-linux-amd64 ;;
  aarch64-unknown-linux-gnu) file=byoa-linux-arm64 ;;
  x86_64-pc-windows-msvc) file=byoa-windows-amd64.exe ;;
  aarch64-pc-windows-msvc) file=byoa-windows-arm64.exe ;;
  *) echo "no byoa for $target" >&2; exit 1 ;;
esac
extension=
[[ "$file" == *.exe ]] && extension=.exe

url="https://github.com/delinoio/mono/releases/download/byoa%40$version"
licenses="LICENSE NOTICE GO-LICENSE THIRD-PARTY-LICENSES.txt"
download=$(mktemp -d)
trap 'rm -rf "$download"' EXIT
for name_in_release in "$file" SHA256SUMS $licenses; do
  curl -fsSL -o "$download/$name_in_release" "$url/$name_in_release"
done
if command -v sha256sum >/dev/null; then
  (cd "$download" && sha256sum --check --ignore-missing SHA256SUMS)
else
  (cd "$download" && shasum -a 256 --check --ignore-missing SHA256SUMS)
fi

mkdir -p src-tauri/binaries src-tauri/byoa-licenses
install -m 0755 "$download/$file" "src-tauri/binaries/$name-$target$extension"
for license in $licenses; do
  install -m 0644 "$download/$license" "src-tauri/byoa-licenses/$license"
done
```

Execute-o antes de `tauri dev` e `tauri build`:

```sh
bash scripts/get-byoa.sh
bash scripts/get-byoa.sh x86_64-apple-darwin
```

O primeiro comando usa o destino de compilação da sua máquina. Adicione `src-tauri/binaries` e `src-tauri/byoa-licenses` ao `.gitignore`.

### Aplicativos universais para macOS

Para o destino `universal-apple-darwin`, o Tauri precisa de três arquivos: um para cada arquitetura e um que contenha ambas. Baixe os dois arquivos com o script e combine-os:

```sh
cd src-tauri/binaries
lipo -create -output my-app-byoa-universal-apple-darwin \
  my-app-byoa-aarch64-apple-darwin my-app-byoa-x86_64-apple-darwin
```

## Configure o pacote {#configure-the-bundle}

Em `src-tauri/tauri.conf.json`, adicione o executável e as licenças ao objeto `bundle`:

```json
{
  "bundle": {
    "externalBin": ["binaries/my-app-byoa"],
    "resources": { "byoa-licenses/": "licenses/byoa/" }
  }
}
```

Os arquivos de licença são obrigatórios. Um aplicativo que contém o `byoa` também deve conter `LICENSE`, `NOTICE`, `GO-LICENSE` e `THIRD-PARTY-LICENSES.txt`.

Os comandos `tauri build` e `cargo build` falham quando o executável para o destino de compilação está ausente.

## Localize o executável em tempo de execução

O Tauri coloca o sidecar no mesmo diretório do executável do seu aplicativo e remove o destino de compilação do nome do sidecar. Isso se aplica tanto a `tauri dev` quanto aos pacotes:

| Local                 | Caminho do sidecar                           |
| --------------------- | -------------------------------------------- |
| `tauri dev`           | `src-tauri/target/debug/my-app-byoa`         |
| Aplicativo para macOS | `My App.app/Contents/MacOS/my-app-byoa`      |
| Pacote do Linux       | `/usr/bin/my-app-byoa`                       |
| Windows               | `my-app-byoa.exe` no diretório de instalação |

Monte o caminho a partir do caminho do executável do seu aplicativo e passe-o para `command_path`, como no [exemplo do Tauri](/pt-BR/guide/byoa/tauri#set-the-policy).

Com o ambiente de execução `tauri-runtime-cef`, os pacotes Debian ou RPM colocam o executável do seu aplicativo em `/usr/share/<product-name>`, mas o sidecar fica em `/usr/bin`. Nesse caso, no Linux, procure o sidecar também em `/usr/bin`.

Instale cada pacote em uma máquina com uma instalação limpa e verifique se a lista de agentes aparece. Quando o caminho está incorreto, o aplicativo exibe **O BYOA não está instalado**.

## Assine o aplicativo

- Os executáveis para macOS desta versão são assinados e notarizados pela Delino. Assine e notarize seu aplicativo completo como de costume.
- Os executáveis para Windows não têm assinatura. Assine-os junto com seu aplicativo.

## Disponibilize um agente para o usuário

O BYOA não inclui nem instala agentes. Você tem as seguintes opções:

- **O usuário instala o agente.** O componente React `AgentSetup` exibe o comando oficial de instalação com um botão para copiar e um botão **Verificar novamente**. Você não precisa escrever código.
- **Seu aplicativo instala o agente.** Execute o instalador oficial do fornecedor na própria tela de configuração do seu aplicativo. Em seguida, solicite a lista de agentes novamente.
- **Você conhece o caminho.** Informe o caminho absoluto em `agent_path` na política. Nesse caso, o BYOA não usa nenhuma outra instalação desse agente.

Use sempre o programa original do fornecedor sem modificações e leia antes [os termos do fornecedor](/pt-BR/guide/byoa/agents#vendor-terms).

## Atualize o byoa

1. Altere a versão no script de download e a `tag` em `Cargo.toml` para a nova versão.
2. Atualize os três pacotes npm juntos. Eles sempre têm a mesma versão.
3. Compile seu aplicativo e teste a lista de agentes, um login, uma execução com solicitação de permissão e uma execução cancelada.

O comando, o plugin e os pacotes npm podem ter versões diferentes. Eles funcionam em conjunto quando usam a mesma versão principal do protocolo. Caso contrário, o aplicativo exibe **O BYOA precisa de uma atualização**.

## Próximos passos

- [Segurança e dados](/pt-BR/guide/byoa/security) traz uma lista de verificação para o lançamento do seu aplicativo.
- [Solução de problemas](/pt-BR/guide/byoa/troubleshooting) lista os erros que seus usuários podem encontrar.
