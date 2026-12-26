# Images des runners

Un runner démarre à partir d’une image OwnSand. L’image doit contenir les outils nécessaires au travail à effectuer, car chaque runner démarre dans un nouveau bac à sable que SandRun supprime une fois le travail terminé.

Un profil de runner peut avoir deux sources :

- **Image de base OwnSand du système d’exploitation invité :** l’image que vous avez installée sur les appareils.
- **Modèle OwnSand :** le disque sauvegardé d’un bac à sable dans lequel vous avez installé vos outils.

L’image de base Linux que vous créez pour OwnSand ne contient que BusyBox. Elle suffit pour tester les sessions de développement, mais pas pour les tâches GitHub Actions, les sessions d’agent ou les compilations courantes. Commencez par [fournir une image Linux plus complète](/fr/guide/ownsand/larger-linux-image), par exemple une image Debian ou Ubuntu. Ajoutez ensuite vos outils à l’aide d’un modèle.

## Prérequis pour chaque type de travail

Tous les runners ont besoin d’un accès à Internet. SandRun crée chaque bac à sable avec un accès réseau sortant.

| Travail                   | L’image doit contenir                                                                                                                                                                | Ce que SandRun installe en cas d’absence         |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------ |
| Tâches GitHub Actions     | `/bin/sh`, `curl` ou `wget`, `tar` avec gzip, `sha256sum` ou `shasum`. Sous Linux : une distribution prise en charge par le runner GitHub Actions, avec son gestionnaire de paquets. | Runner GitHub Actions dans `/opt/actions-runner` |
| Cursor                    | `/bin/sh`, `curl`, `bash`                                                                                                                                                            | CLI Cursor (`agent`)                             |
| Devin                     | `/bin/sh`, `git`, `curl`, `bash`                                                                                                                                                     | CLI Devin (`devin`)                              |
| Sessions de développement | `/bin/sh`, `tar`, `xargs` et les outils de votre projet                                                                                                                              | Rien                                             |

- Si l’image contient déjà le runner GitHub Actions dans `/opt/actions-runner`, SandRun l’utilise. Il en va de même pour `agent` et `devin` s’ils se trouvent dans le `PATH` ou dans `~/.local/bin`.
- SandRun installe ces programmes à chaque démarrage d’un runner. Si votre image les contient, les runners démarrent plus vite et ne dépendent pas du téléchargement.
- `curl` et `bash` ne sont nécessaires à un agent que si SandRun doit installer son programme. Les programmes d’installation des fournisseurs utilisent également des commandes courantes telles que `tar`, `mktemp` et `sha256sum`.
- Cursor n’a pas besoin de `git` pour démarrer, mais son agent a besoin de `git` pour cloner un dépôt.
- Pour GitHub Actions, GitHub prend notamment en charge les distributions Linux suivantes : Debian 10, Ubuntu 20.04, Fedora 29 et Red Hat Enterprise Linux 8, ou les versions ultérieures. Alpine Linux ne figure pas dans la liste.

## Propriétés d’un runner

- Les commandes, les tâches et les sessions s’exécutent en tant que `root` dans les systèmes invités Linux et macOS. Certains outils, comme Homebrew, refusent de s’exécuter en tant que `root`. Utilisez un autre utilisateur pour ces outils dans vos scripts.
- Un système invité Linux ne dispose pas de gestionnaire de services tel que `systemd`. Un service que vous installez ne démarre pas automatiquement. Démarrez-le dans la tâche ou la session.
- SandRun n’installe ni ne démarre Docker. Les tâches en conteneur, les conteneurs de services et les actions Docker de GitHub Actions nécessitent Docker. Ne les utilisez donc pas à moins de les avoir testés avec votre image.
- L’architecture de l’image doit correspondre à celle de l’appareil. Un modèle `amd64` ne fonctionne pas sur un appareil `arm64`.

## Créer un modèle

Vous avez besoin de la [CLI OwnSand](/fr/guide/ownsand) ou de la console OwnSand, ainsi que d’une clé API OwnSand. Les commandes utilisent une image de base Debian ou Ubuntu.

1. Créez un bac à sable. Utilisez le plus petit disque qui suffit à vos besoins, car un profil de runner ne peut pas utiliser un disque plus petit que celui du modèle.

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 2h --max-ttl 1d
   ```

2. Installez les outils. Cet exemple ajoute les outils nécessaires aux agents et aux compilations en C ou C++.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- sh -c 'apt-get update && apt-get install -y bash build-essential ca-certificates curl git tar xz-utils'
   ```

3. Facultatif : installez un programme d’agent pour accélérer le démarrage des runners. Cet exemple installe la CLI Cursor.

   ```sh
   ownsand sandbox exec --timeout 30m <sandbox-id> -- bash -c 'curl -fsS https://cursor.com/install | bash'
   ```

4. Enregistrez un instantané et copiez son identifiant. Répétez la deuxième commande jusqu’à ce que l’état soit `SNAPSHOT_STATE_READY`.

   ```sh
   ownsand snapshot create <sandbox-id>
   ownsand snapshot get <snapshot-id>
   ```

5. Si vous disposez de plusieurs appareils pour ce travail, exportez l’instantané. Sans exportation, seul l’appareil qui contient l’instantané peut démarrer des runners à partir de celui-ci.

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

   OwnSand facture le stockage des instantanés exportés. Un instantané exporté fonctionne sur les appareils dotés du même système d’exploitation et de la même architecture.

6. Créez le modèle et copiez son identifiant à partir de la sortie de la commande :

   ```sh
   ownsand template create --name linux-ci --snapshot <snapshot-id>
   ```

7. Supprimez le bac à sable :

   ```sh
   ownsand sandbox delete <sandbox-id>
   ```

8. Dans la console SandRun, créez ou modifiez un profil de runner. Sélectionnez **Modèle OwnSand** dans **Source**, puis saisissez l’**identifiant du modèle**.

Lorsque la liaison est active, SandRun vérifie le modèle à l’enregistrement du profil. Il refuse tout modèle qui n’existe pas ou dont le système invité est différent.

**Avertissement :** chaque tâche ou session qui utilise le modèle a accès à l’intégralité de son contenu. N’y enregistrez pas d’identifiants d’accès de longue durée. Si un outil nécessite un identifiant d’accès, utilisez-en un qui accorde le minimum de droits possible.

## Modèles macOS

- Créez d’abord l’image de base macOS sur le Mac. Le [guide OwnSand](/fr/guide/ownsand) explique comment procéder.
- Un Mac peut exécuter au maximum deux bacs à sable macOS simultanément. Il s’agit d’une limite imposée par Apple, qui inclut les bacs à sable que SandRun n’a pas créés.
- OwnSand exécute au maximum un bac à sable d’une même origine macOS à la fois. Tous les bacs à sable et modèles que vous avez créés à partir du même bac à sable macOS ont la même origine. Un profil utilisant un modèle macOS ne peut donc exécuter qu’un seul runner à la fois, même si vous disposez de plusieurs Mac.
- Supprimez le bac à sable source après avoir créé le modèle. Tant qu’il existe, aucun runner ne peut démarrer à partir du modèle.

Pour exécuter deux runners macOS simultanément, utilisez l’image de base comme source ou créez un deuxième modèle à partir d’un autre bac à sable et utilisez-le dans un deuxième profil.

## Mettre à jour une image

1. Créez un bac à sable à partir du modèle actuel avec `ownsand sandbox create --template <template-id>`.
2. Mettez à jour les outils, enregistrez un nouvel instantané et créez un nouveau modèle.
3. Modifiez l’**identifiant du modèle** dans le profil de runner.

Les runners déjà démarrés conservent l’ancienne image. Les nouveaux runners utilisent la nouvelle. Une fois le dernier runner utilisant l’ancienne image arrêté, supprimez l’ancien modèle et son instantané dans OwnSand.

## Tester une image

SandRun supprime un runner si son démarrage échoue, ce qui vous empêche de l’examiner. Testez plutôt l’image dans OwnSand. Créez un bac à sable à partir du modèle avec les mêmes ressources que celles du profil, puis exécutez les commandes nécessaires à votre travail :

```sh
ownsand sandbox exec <sandbox-id> -- sh -c 'command -v curl bash git tar sha256sum && uname -m && curl -fsSI https://github.com | head -n 1'
```

La commande affiche le chemin de chaque outil, l’architecture et le code d’état HTTP de GitHub. L’absence d’un chemin indique que vous devez installer l’outil correspondant.
