# GitHub Actions

SandRun exécute des tâches GitHub Actions sur vos appareils. Lorsque GitHub met en file d’attente une tâche portant une étiquette SandRun, SandRun démarre un nouveau bac à sable, l’enregistre comme exécuteur auto-hébergé pour une seule tâche, puis le supprime une fois la tâche terminée.

## Avant de commencer

Vous avez besoin des éléments suivants :

- Une organisation GitHub sur github.com et un compte GitHub disposant d’un accès administrateur à cette organisation, par exemple celui d’un propriétaire de l’organisation. SandRun ne connecte l’organisation que pour un tel compte. Les comptes personnels et GitHub Enterprise Server ne sont pas pris en charge.
- Un accès administrateur à SandRun dans votre organisation Delino et des appareils OwnSand dans cette organisation. Consultez [Utiliser les appareils OwnSand](/fr/guide/sandrun/ownsand-link).
- Une image qui répond aux [exigences des tâches GitHub Actions](/fr/guide/sandrun/images). L’image de base BusyBox ne répond pas à ces exigences.
- Un compte de facturation disposant d’un abonnement actif et de crédit, auquel votre organisation Delino est associée. Chaque tâche qui démarre sur un exécuteur SandRun coûte 5 crédits. Consultez [Configurer la facturation](/fr/guide/accounts-billing#set-up-billing).

## Connecter une organisation GitHub

1. Dans la [console SandRun](https://console.delino.io/products/sandrun), ouvrez **Intégrations** et sélectionnez **Connecter GitHub**.
2. Dans GitHub, sélectionnez l’organisation. Sélectionnez tous les dépôts ou uniquement ceux dont SandRun doit exécuter les tâches. Installez l’application et approuvez la demande.
3. GitHub vous redirige vers la console SandRun, qui associe l’installation. Si la console vous demande de choisir une organisation, sélectionnez l’organisation SandRun dans laquelle vous avez commencé, puis sélectionnez **Associer l’installation**.

La section **GitHub** de la page **Intégrations** affiche l’organisation avec l’état **Active** et son groupe d’exécuteurs.

Le lien qu’ouvre **Connecter GitHub** est à usage unique et expire au bout de 10 minutes. S’il a expiré, recommencez depuis la page **Intégrations**. Une organisation GitHub ne peut être associée qu’à une seule organisation SandRun. Une organisation SandRun peut connecter plusieurs organisations GitHub.

L’application dispose des autorisations suivantes :

| Autorisation                                      | Utilisation                                                                                                                         |
| ------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| Organisation, exécuteurs auto-hébergés : écriture | Créer et supprimer des exécuteurs, répertorier les groupes d’exécuteurs et vérifier votre accès administrateur lors de la connexion |
| Dépôt, actions : lecture                          | Recevoir un événement lorsqu’une tâche est mise en file d’attente, démarre ou se termine                                            |
| Dépôt, métadonnées : lecture                      | GitHub l’exige pour toutes les applications                                                                                         |

L’application ne peut pas lire votre code. Une tâche accède au dépôt à l’aide de son propre `GITHUB_TOKEN`, comme sur tout autre exécuteur.

## Sélectionner les dépôts

Une tâche ne s’exécute dans SandRun que si les deux conditions suivantes sont remplies :

- L’application GitHub est installée sur le dépôt. Sinon, SandRun ne voit pas la tâche. Vous pouvez modifier la sélection des dépôts dans les paramètres de l’application dans GitHub.
- Le groupe d’exécuteurs autorise le dépôt. SandRun enregistre ses exécuteurs dans le groupe **Default**, sauf si vous en sélectionnez un autre.

Pour utiliser un autre groupe d’exécuteurs, créez-le d’abord dans GitHub. GitHub n’autorise les groupes supplémentaires qu’avec les offres Team et Enterprise. Ouvrez ensuite **Intégrations**, sélectionnez **Changer le groupe d’exécuteurs**, puis sélectionnez le groupe. Les exécuteurs qui démarrent après la modification utilisent le nouveau groupe.

## Créer un profil d’exécuteur

1. Ouvrez **Profils d’exécuteur** et sélectionnez **Créer un profil d’exécuteur**.
2. Définissez **Type de charge de travail** sur **Tâche GitHub** et remplissez les autres champs. La page [Profils d’exécuteur](/fr/guide/sandrun/profiles) les décrit.
3. Enregistrez le profil. La liste affiche l’étiquette à utiliser pour `runs-on`, avec un bouton permettant de la copier.

L’étiquette se compose du préfixe `sandrun-` suivi du nom du profil. Définissez le **TTL maximal** sur une valeur supérieure à la durée de votre tâche la plus longue, car un bac à sable qui atteint cette limite s’arrête en plein milieu de la tâche.

## Utiliser l’étiquette dans un workflow

Pour un profil nommé `linux-build` :

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]

jobs:
  test:
    runs-on: sandrun-linux-build
    timeout-minutes: 60
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v6
      - run: make test
```

Règles relatives à `runs-on` :

- Utilisez exactement une étiquette SandRun. Vous pouvez ajouter `self-hosted`, par exemple `runs-on: [self-hosted, sandrun-linux-build]`.
- N’ajoutez pas d’autres étiquettes, telles que `linux` ou `x64`. SandRun ignore les tâches qui portent de telles étiquettes et celles-ci restent en file d’attente dans GitHub.
- L’étiquette doit correspondre au nom d’un profil existant. SandRun ignore tous les autres noms.

Pour exécuter une tâche sur deux systèmes, placez les deux étiquettes dans une matrice :

```yaml
jobs:
  build:
    strategy:
      matrix:
        runner: [sandrun-linux-build, sandrun-macos-build]
    runs-on: ${{ matrix.runner }}
    steps:
      - uses: actions/checkout@v6
      - run: ./build.sh
```

## Ce que vous voyez lors de l’exécution d’une tâche

1. GitHub affiche la tâche comme étant en file d’attente. Les pages **Vue d’ensemble** et **Demandes** de SandRun affichent une demande avec l’état **En file d’attente**, le dépôt et le nom de la tâche.
2. SandRun crée un bac à sable et démarre le programme de l’exécuteur. La page **Exécuteurs** affiche successivement les états **Création en cours**, **Préparation en cours** et **En attente de tâches**. Le premier démarrage d’une image dépourvue du programme de l’exécuteur prend plus de temps, car SandRun doit l’installer.
3. GitHub attribue la tâche à un exécuteur. La demande passe à l’état **En cours d’exécution** et l’exécuteur à l’état **Occupé**. Dans GitHub, le nom de l’exécuteur se compose du préfixe `sandrun-` suivi de son identifiant d’exécuteur.
4. La tâche se termine. La demande passe à l’état **Terminée** avec le motif **Terminée**, que la tâche ait réussi ou échoué. Les journaux et le résultat de la tâche sont disponibles dans GitHub.

C’est GitHub, et non SandRun, qui sélectionne l’exécuteur d’une tâche. Lorsque deux tâches portant la même étiquette sont en attente, l’exécuteur que SandRun a démarré pour l’une peut prendre en charge l’autre. SandRun démarre un exécuteur pour chaque tâche en attente, de sorte que chaque tâche dispose d’un exécuteur.

## Annulation, limites de temps et réexécutions

| Événement                                                                     | Résultat                                                                                                                                                                                                                                               |
| ----------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Vous annulez le workflow pendant que la tâche est en attente                  | La demande se termine avec l’état **Annulée**. SandRun supprime l’exécuteur devenu inutile.                                                                                                                                                            |
| Vous annulez le workflow pendant l’exécution de la tâche                      | GitHub arrête la tâche sur l’exécuteur. SandRun supprime le bac à sable.                                                                                                                                                                               |
| La tâche atteint la limite `timeout-minutes`                                  | GitHub annule la tâche. La valeur par défaut de GitHub est de 360 minutes.                                                                                                                                                                             |
| La demande dépasse la **Durée maximale en file d’attente**                    | La demande se termine avec l’état **Expirée**. SandRun ne démarre aucun exécuteur pour cette demande, mais la tâche reste en file d’attente dans GitHub jusqu’à ce qu’un exécuteur la prenne en charge ou que GitHub y mette fin au bout de 24 heures. |
| Un administrateur sélectionne **Annuler** pour une demande en attente         | Même résultat que ci-dessus : la tâche reste en file d’attente dans GitHub. Annulez également le workflow dans GitHub.                                                                                                                                 |
| Le bac à sable atteint le **TTL maximal** ou un appareil devient indisponible | L’exécuteur disparaît. GitHub marque la tâche comme ayant échoué après la perte de connexion.                                                                                                                                                          |
| Vous réexécutez la tâche                                                      | GitHub crée une nouvelle tâche. SandRun crée donc une nouvelle demande et un nouveau bac à sable.                                                                                                                                                      |

## Données entre les tâches

Chaque tâche démarre dans un nouveau bac à sable. Les fichiers, les conteneurs et les caches d’outils de la tâche précédente ne sont pas disponibles. Pour conserver des données entre les tâches, utilisez les méthodes suivantes :

- `actions/cache` et `actions/upload-artifact` enregistrent les données dans GitHub.
- Un [modèle](/fr/guide/sandrun/images) contient les outils et les dépendances dont toutes les tâches ont besoin.

## Fonctionnalités nécessitant une configuration supplémentaire

- **Tâches en conteneur, conteneurs de services et actions Docker :** GitHub ne les prend en charge que sous Linux avec Docker. SandRun n’installe pas Docker et ne le démarre pas. Ne les utilisez que si vous les avez testés avec votre image.
- **Actions de configuration**, telles que `actions/setup-node` : elles téléchargent l’outil à chaque tâche. Installez l’outil dans l’image pour gagner du temps.
- **Homebrew sous macOS :** les tâches s’exécutent en tant que `root`, et Homebrew refuse de s’exécuter en tant que `root`. Installez les paquets dans l’image.
- **Tâches Windows :** non disponibles.

## Dépôts publics et forks

**Avertissement :** une pull request provenant d’un fork peut exécuter son propre code sur un exécuteur auto-hébergé. Chaque tâche dispose d’une nouvelle machine virtuelle et ne peut pas se connecter à votre réseau local, mais elle peut utiliser les ressources de votre appareil et accéder à Internet. GitHub recommande de réserver les exécuteurs auto-hébergés aux dépôts privés.

- Chaque groupe d’exécuteurs dans GitHub dispose d’un paramètre permettant d’autoriser les dépôts publics. Laissez-le désactivé, sauf si vous acceptez le risque.
- Dans les paramètres Actions de l’organisation GitHub, exigez une approbation pour les workflows des contributeurs externes.
- Ne placez pas de secrets dans l’image. Tout le code exécuté dans le cadre de la tâche peut les lire.

## Suspendre, désinstaller ou déconnecter

- Lorsque vous suspendez l’application dans GitHub, l’installation passe à l’état **Suspendue**. SandRun annule les demandes en attente associées à cette installation et ignore les nouvelles tâches jusqu’à ce que vous réactiviez l’application.
- Lorsque vous désinstallez l’application dans GitHub, l’installation passe à l’état **Supprimée**. Sélectionnez **Dissocier** pour la retirer de la liste.
- Lorsque vous sélectionnez **Dissocier** dans **Intégrations**, SandRun annule les demandes en attente et supprime les exécuteurs en attente. Les tâches sur les exécuteurs occupés peuvent toujours se terminer dans GitHub, mais SandRun ne les affiche plus. L’application reste installée dans GitHub.

Pour reconnecter la même organisation GitHub, désinstallez l’application dans GitHub, puis sélectionnez **Connecter GitHub**.

Si vous renommez l’organisation GitHub et que les nouveaux exécuteurs ne démarrent pas, dissociez l’installation, puis reconnectez-la.

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images)
- [File d’attente et exécuteurs](/fr/guide/sandrun/queue)
- [Dépannage](/fr/guide/sandrun/troubleshooting)
