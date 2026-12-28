# Installer et mettre à jour DeliDev

Ouvrez la [page des versions de DeliDev](https://github.com/delinoio/mono/releases?q=delidev&expanded=true). Choisissez une version publiée portant l’étiquette `@apps/delidev@<version>`. Téléchargez le programme d’installation et le fichier `SHA256SUMS` de cette version. [Vérifiez la somme de contrôle](/fr/guide/getting-started/downloads#check) à l’aide du nom de fichier du programme d’installation avant de l’ouvrir.

## Choisir un programme d’installation pour ordinateur

- **macOS :** choisissez l’image disque `arm64` pour les Mac équipés d’une puce Apple ou `x64` pour les Mac équipés d’un processeur Intel. Ouvrez le fichier `.dmg`, copiez DeliDev dans le dossier Applications et ouvrez la copie. L’archive `.app.tar.gz` est destinée aux mises à jour. DeliDev nécessite macOS 13 ou une version ultérieure.
- **Windows x64 :** exécutez le programme d’installation dont le nom se termine par `setup.exe`. Il installe l’application pour votre compte utilisateur sans nécessiter de droits d’administrateur.
- **Linux x64 :** ouvrez le fichier `.deb` ou `.rpm` avec votre gestionnaire de paquets. Pour obtenir une version autonome, téléchargez l’AppImage, rendez-la exécutable dans les propriétés du fichier et ouvrez-la.

Les versions mobiles sont réservées aux tests internes. Ces fichiers pour ordinateur ne peuvent pas être installés sur un téléphone.

## Mettre à jour l’application

Au démarrage, les applications macOS et Windows ainsi que l’AppImage recherchent une mise à jour, la téléchargent et en vérifient la signature. Quittez l’application pour installer la mise à jour vérifiée, puis rouvrez-la pour utiliser la nouvelle version. Sous macOS, vous devez disposer des droits d’écriture sur l’application et sur le dossier qui la contient. Sinon, installez manuellement la nouvelle version à partir de l’image disque.

Pour les installations à partir de paquets Debian et RPM, téléchargez et vérifiez le nouveau paquet, puis installez-le avec le gestionnaire de paquets. Après le redémarrage de l’application, vérifiez la version dans les **Paramètres**.
