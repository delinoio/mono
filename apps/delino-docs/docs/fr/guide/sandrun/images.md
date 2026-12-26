# Images des exécuteurs

Un exécuteur démarre à partir d’une image OwnSand. L’image doit contenir les outils nécessaires au travail à effectuer, car chaque exécuteur démarre dans un nouveau bac à sable que SandRun supprime une fois le travail terminé.

Un profil d’exécuteur peut utiliser l’une des deux sources suivantes :

- **Image de base OwnSand du système d’exploitation invité** : l’image que vous avez installée sur les appareils.
- **Modèle OwnSand** : le disque sauvegardé d’un bac à sable dans lequel vous avez installé vos outils.

L’image de base Linux que vous créez pour OwnSand ne contient que BusyBox. Elle suffit pour tester les sessions de développement, mais pas pour les tâches GitHub Actions, les sessions d’agent ou les compilations courantes. Commencez par [fournir une image Linux plus complète](/fr/guide/ownsand/larger-linux-image), par exemple une image Debian ou Ubuntu. Ajoutez ensuite vos outils à l’aide d’un modèle.

## Prérequis pour chaque type de travail

Tous les exécuteurs ont besoin d’un accès à Internet. SandRun crée chaque bac à sable avec un accès réseau sortant.

| Travail                   | Contenu requis dans l’image                                                                                                                                                            | Ce que SandRun installe si nécessaire               |
| ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------- |
| Tâches GitHub Actions     | `/bin/sh`, `curl` ou `wget`, `tar` avec gzip, `sha256sum` ou `shasum`. Sous Linux : une distribution prise en charge par l’exécuteur GitHub Actions, avec son gestionnaire de paquets. | Exécuteur GitHub Actions dans `/opt/actions-runner` |
| Claude Code               | `/bin/sh`, `git` 2.24 ou version ultérieure, `curl`, `bash`                                                                                                                            | Claude Code 2.1.224 ou version ultérieure           |
| Cursor                    | `/bin/sh`, `curl`, `bash`                                                                                                                                                              | CLI Cursor (`agent`)                                |
| Devin                     | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                                       | CLI Devin (`devin`)                                 |
| Sessions de développement | `/bin/sh`, `tar`, `xargs` et les outils de votre projet                                                                                                                                | Rien                                                |

- Si l’image contient déjà l’exécuteur GitHub Actions dans `/opt/actions-runner`, SandRun l’utilise. Il en va de même pour `claude`, `agent` et `devin` s’ils se trouvent dans le `PATH` ou dans `~/.local/bin`. SandRun ne réinstalle `claude` que si sa version est antérieure à 2.1.224.
- SandRun installe ces programmes à chaque démarrage d’un exécuteur. Si votre image les contient, les exécuteurs démarrent plus vite et ne dépendent pas du téléchargement.
- Un agent n’a besoin de `curl` et de `bash` que si SandRun doit installer son programme. Les programmes d’installation des fournisseurs utilisent aussi des commandes courantes comme `tar`, `mktemp` et `sha256sum`.
- Cursor n’a pas besoin de `git` pour démarrer, mais son agent a besoin de `git` pour cloner un dépôt.
- Pour GitHub Actions, GitHub prend notamment en charge les distributions Linux suivantes : Debian 10, Ubuntu 20.04, Fedora 29 et Red Hat Enterprise Linux 8, ainsi que les versions ultérieures. Alpine Linux ne figure pas dans la liste.

## Caractéristiques d’un exécuteur

- Les commandes, les tâches et les sessions s’exécutent en tant que `root` dans les systèmes invités Linux et macOS. Certains outils, comme Homebrew, refusent de s’exécuter en tant que `root`. Dans vos scripts, utilisez un autre compte utilisateur pour ces outils.
- Un système invité Linux ne dispose pas de gestionnaire de services tel que `systemd`. Les services que vous installez ne démarrent pas automatiquement : démarrez-les dans la tâche ou la session.
- SandRun n’installe pas et ne démarre pas Docker. Les tâches en conteneur, les conteneurs de service et les actions Docker de GitHub Actions nécessitent Docker. Ne les utilisez donc que si vous les avez testés avec votre image.
- L’architecture de l’image doit correspondre à celle de l’appareil. Un modèle `amd64` ne fonctionne pas sur un appareil `arm64`.

## Créer un modèle

Vous avez besoin de la [CLI OwnSand](/fr/guide/ownsand) ou de la console OwnSand, ainsi que d’une clé API OwnSand. Les commandes utilisent une image de base Debian ou Ubuntu.

1. Créez un bac à sable. Choisissez la plus petite taille de disque qui répond à vos besoins, car un profil d’exécuteur ne peut pas utiliser un disque plus petit que celui du modèle.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Installez les outils. Cet exemple ajoute les outils nécessaires aux agents et aux compilations en C ou C++.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Facultatif : installez le programme d’un agent pour accélérer le démarrage des exécuteurs. Cet exemple installe Claude Code.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
   ```

4. Enregistrez un instantané et copiez son identifiant. Répétez la deuxième commande jusqu’à ce que l’état soit `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Si vous disposez de plusieurs appareils pour ce travail, exportez l’instantané. Sans exportation, seul l’appareil qui contient l’instantané peut démarrer des exécuteurs à partir de celui-ci.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand facture le stockage des instantanés exportés. Un instantané exporté fonctionne sur les appareils dotés du même système d’exploitation et de la même architecture.

6. Créez le modèle et copiez son identifiant depuis la sortie de la commande :

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Supprimez le bac à sable :

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. Dans la console SandRun, créez ou modifiez un profil d’exécuteur. Dans **Source**, sélectionnez **Modèle OwnSand**, puis renseignez le champ **Identifiant du modèle**.

Lorsque la liaison est active, SandRun vérifie le modèle à l’enregistrement du profil. Il refuse tout modèle qui n’existe pas ou dont le système invité est différent.

**Avertissement :** chaque tâche ou session qui utilise le modèle a accès à tout son contenu. N’y enregistrez pas d’identifiants de longue durée. Si un outil nécessite un identifiant, utilisez-en un dont les droits d’accès sont aussi restreints que possible.

## Modèles macOS

- Créez d’abord l’image de base macOS sur le Mac. Le [guide OwnSand](/fr/guide/ownsand) explique comment procéder.
- Un Mac peut exécuter au maximum deux bacs à sable macOS simultanément. Cette limite imposée par Apple inclut les bacs à sable que SandRun n’a pas créés.
- OwnSand ne peut exécuter qu’un seul bac à sable à la fois pour une même origine macOS. Tous les bacs à sable et modèles que vous avez créés à partir du même bac à sable macOS ont la même origine. Un profil utilisant un modèle macOS ne peut donc faire tourner qu’un seul exécuteur à la fois, même si vous disposez de plusieurs Mac.
- Supprimez le bac à sable source après avoir créé le modèle. Tant qu’il existe, aucun exécuteur ne peut démarrer à partir du modèle.

Pour faire tourner deux exécuteurs macOS en même temps, utilisez l’image de base comme source ou créez un deuxième modèle à partir d’un autre bac à sable et utilisez-le dans un deuxième profil.

## Mettre à jour une image

1. Créez un bac à sable à partir du modèle actuel avec `ownsand sandbox create --template <template-id>`.
2. Mettez à jour les outils, enregistrez un nouvel instantané et créez un nouveau modèle.
3. Modifiez le champ **Identifiant du modèle** dans le profil d’exécuteur.

Les exécuteurs déjà démarrés conservent l’ancienne image. Les nouveaux exécuteurs utilisent la nouvelle. Une fois le dernier exécuteur utilisant l’ancienne image arrêté, supprimez l’ancien modèle et son instantané dans OwnSand.

## Tester une image

SandRun supprime tout exécuteur dont le démarrage échoue : vous ne pouvez donc pas l’examiner. Testez plutôt l’image dans OwnSand. Créez un bac à sable à partir du modèle avec les mêmes ressources que celles du profil, puis exécutez les commandes nécessaires à votre travail :

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

La commande affiche le chemin de chaque outil, l’architecture et le code d’état HTTP de GitHub. Si le chemin d’un outil ne s’affiche pas, vous devez installer cet outil.
