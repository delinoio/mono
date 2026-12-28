# Instalar e atualizar o DeliDev

Abra a página de [versões do DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true). Escolha uma versão publicada com a tag `@apps/delidev@<version>`. Baixe o instalador e o arquivo `SHA256SUMS` dessa versão. [Verifique a soma de verificação](/pt-BR/guide/getting-started/downloads#check) usando o nome do arquivo do instalador antes de abri-lo.

## Escolher um instalador para computador

- **macOS:** Escolha a imagem de disco `arm64` para Macs com chip da Apple ou `x64` para Macs com processador Intel. Abra o arquivo `.dmg`, copie o DeliDev para a pasta Aplicativos e abra a cópia. O arquivo `.app.tar.gz` é destinado a atualizações. O DeliDev requer o macOS 13 ou posterior.
- **Windows x64:** Execute o instalador cujo nome termina em `setup.exe`. Ele instala o aplicativo para a sua conta de usuário sem exigir privilégios de administrador.
- **Linux x64:** Abra o arquivo `.deb` ou `.rpm` com o gerenciador de pacotes. Para obter uma cópia independente, baixe o AppImage, marque-o como executável nas propriedades do arquivo e abra-o.

As versões para dispositivos móveis são destinadas a testes internos. Não é possível instalar esses arquivos para computador em um celular.

## Atualizar o aplicativo

Ao iniciar, os aplicativos para macOS e Windows e o AppImage procuram uma atualização, fazem o download e verificam a assinatura. Encerre o aplicativo para instalar a atualização verificada e abra-o novamente para executar a nova versão. No macOS, você precisa ter permissão de gravação tanto no aplicativo quanto na pasta que o contém. Caso contrário, faça a instalação manualmente usando a nova imagem de disco.

Para instalações com pacotes Debian e RPM, baixe e verifique o novo pacote e, em seguida, instale-o com o gerenciador de pacotes. Confira a versão em **Configurações** após reiniciar o aplicativo.
