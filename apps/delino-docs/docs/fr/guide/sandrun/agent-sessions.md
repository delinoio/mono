# Sessions d’agent

SandRun exécute des sessions cloud d’agents de programmation sur vos appareils. Le service d’agents du fournisseur conserve le contrôle de la session et effectue les appels au modèle. Les commandes, les modifications de fichiers et le dépôt se trouvent dans un bac à sable sur votre appareil.

SandRun prend en charge Cursor et Devin sur les systèmes invités Linux et macOS. OpenAI Codex n’est pas disponible : la console le répertorie, mais vous ne pouvez pas enregistrer de profil d’exécuteur pour ce fournisseur.

SandRun n’exécute plus de sessions Claude Code. Si vous disposez d’une intégration Claude Code, supprimez ses profils d’exécuteur, puis l’intégration, et révoquez la clé d’environnement auprès de Claude.

Si vous souhaitez permettre à un agent sur votre propre ordinateur d’utiliser un autre système, vous n’avez pas besoin de cette page. Utilisez le [serveur MCP](/fr/guide/sandrun/mcp).

## Prérequis par fournisseur

| Élément                       | Cursor                                                                      | Devin                                                                                    |
| ----------------------------- | --------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| Fonctionnalité du fournisseur | [Pools auto-hébergés](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)                                |
| Offre du fournisseur          | Enterprise                                                                  | Pro, Max ou Teams                                                                        |
| Rôle chez le fournisseur      | Administrateur d’équipe                                                     | Administrateur de compte ou rôle disposant de l’autorisation d’écriture sur les outposts |
| Identifiants pour SandRun     | Clé API du compte de service                                                | Jeton API et jeton d’outpost                                                             |
| Paramètre dans SandRun        | Nom du pool                                                                 | Nom de l’outpost                                                                         |
| Programme dans l’exécuteur    | `agent`                                                                     | `devin`                                                                                  |

Les offres et les tarifs des fournisseurs peuvent changer. Consultez la documentation du fournisseur.

## Déroulement d’une session

1. Un utilisateur lance une session chez le fournisseur et sélectionne votre environnement, votre pool ou votre outpost.
2. Le fournisseur signale à SandRun qu’une session est en attente. SandRun crée une requête pour le profil d’exécuteur de l’intégration.
3. SandRun crée un bac à sable, installe le programme de l’agent s’il est absent et le lance pour cette seule session.
4. L’agent travaille jusqu’à ce que la session se termine ou reste inactive. Le programme se ferme alors, la requête passe à l’état **Terminée** avec le résultat **Exécution réussie**, et SandRun supprime le bac à sable.

**Avertissement :** Tout le contenu du bac à sable est perdu à la fin de la session. Demandez à l’agent de pousser ses modifications vers le dépôt distant avant la fin de la session. Si un utilisateur reprend une ancienne session, celle-ci dispose d’un nouveau bac à sable.

## Configurer une intégration

Les étapes sont les mêmes pour chaque fournisseur. Commencez par effectuer les préparatifs chez le fournisseur comme indiqué dans les sections ci-dessous.

1. Dans la [console SandRun](https://sandrun.delino.io), ouvrez **Intégrations** et sélectionnez **Créer une intégration d’agent**.
2. Sélectionnez le **Fournisseur**, saisissez un **Nom**, puis renseignez les identifiants et les paramètres. Sélectionnez **Créer l’intégration**.
3. Ouvrez **Profils d’exécuteur** et sélectionnez **Créer un profil d’exécuteur**. Définissez le **Type de charge de travail** sur **Session d’agent** et sélectionnez l’intégration dans **Intégration d’agent**. Utilisez une image contenant les [outils pour ce fournisseur](/fr/guide/sandrun/images).
4. Lancez une session chez le fournisseur. La page **Requêtes** affiche une requête de type **Session d’agent**.

SandRun n’accepte les sessions que si l’intégration dispose d’un profil d’exécuteur et que la liaison OwnSand est **Active**. Si une intégration possède plusieurs profils, toutes les sessions sont acheminées vers le profil le plus ancien. Pour utiliser des tailles ou des systèmes différents, créez un environnement, un pool ou un outpost pour chaque configuration, avec une intégration distincte pour chacun.

## Cursor

La documentation de Cursor utilise également le nom Grok Build pour ce produit.

Préparez Cursor :

1. Un administrateur d’équipe ouvre les paramètres des machines auto-hébergées dans le tableau de bord Cloud Agents et active l’option **Activer les machines auto-hébergées**.
2. Créez un [compte de service](https://cursor.com/docs/account/enterprise/service-accounts) et une clé API pour ce compte. La clé doit disposer de l’autorisation d’exécuter des agents cloud. Les clés utilisateur et les clés personnelles ne fonctionnent pas.
3. Choisissez un nom pour le pool, par exemple `sandrun-linux`. Utilisez un pool sans dépôt associé, que Cursor appelle « any-repo pool ». Si le pool n’existe pas encore, le premier processus de travail le crée. Pour l’enregistrer à l’avance, utilisez l’API Cloud Agents.

Dans SandRun, créez une intégration en sélectionnant le fournisseur Cursor et en renseignant les champs **Clé API du compte de service** et **Nom du pool auto-hébergé Cursor**.

Pour lancer une session, sélectionnez le pool dans l’application web Cloud Agents. Dans Slack, ajoutez `pool=<pool-name>` au message destiné à l’agent. Si un administrateur a limité l’accès au pool à une liste d’utilisateurs, ajoutez le compte de service de SandRun à cette liste.

**Dépôts.** L’agent démarre dans le répertoire personnel, sans dépôt. SandRun n’active pas le clonage automatique de Cursor. L’agent doit cloner lui-même le dépôt. L’image doit donc fournir un identifiant Git pour les dépôts privés. Vous pouvez placer une règle Cursor contenant les instructions de clonage dans `~/.cursor/rules` dans l’image.

**Limites.**

- Une fois la session terminée, le processus de travail attend le message suivant pendant 10 minutes, puis s’arrête.
- Un compte de service Cursor peut surveiller au maximum 4 pools. Utilisez un autre compte de service pour les intégrations supplémentaires.
- Lorsque SandRun met fin à une requête en attente, par exemple lorsque le délai maximal d’attente dans la file est atteint, l’utilisateur voit un message d’erreur dans la session Cursor.

## Devin

Préparez Devin :

1. Dans l’[application Devin](https://app.devin.ai), ouvrez **Paramètres**, **Environnement**, puis **Outposts**, et sélectionnez **Créer un outpost**. Saisissez un nom et sélectionnez la plateforme de votre profil d’exécuteur : Linux ou macOS.
2. Copiez le jeton de l’outpost. Devin ne l’affiche qu’une seule fois.
3. Créez un utilisateur de service disposant de l’autorisation **Écriture sur les outposts**, puis un jeton API pour cet utilisateur. SandRun utilise ce jeton pour recevoir les sessions.

Dans SandRun, créez une intégration en sélectionnant le fournisseur Devin et en renseignant les champs **Jeton API**, **Jeton d’outpost** et **Nom de l’outpost Devin**.

Pour lancer une session, ouvrez **Configuration**, puis **Environnement virtuel** dans une nouvelle session, et sélectionnez l’outpost. Dans Slack, utilisez `!outpost <name>`. L’outpost doit être partagé.

**Dépôts.** Devin utilise le dossier `repos` du répertoire personnel et clone les dépôts manquants. Pour accélérer le démarrage, clonez les dépôts volumineux dans `/root/repos` pour une image Linux ou dans `/var/root/repos` pour une image macOS. Pour les dépôts privés, l’image doit fournir l’identifiant Git.

**Limites.**

- La plateforme de l’outpost doit correspondre au système invité du profil.
- SandRun se connecte à `api.devin.ai`. Il ne prend pas en charge les déploiements dédiés de Devin utilisant une autre adresse.
- Les fonctionnalités du navigateur nécessitent Chrome ou Chromium dans l’image, et les enregistrements d’écran nécessitent `ffmpeg`.

## Modifier ou supprimer une intégration

Pour remplacer un identifiant, ouvrez **Intégrations** et sélectionnez **Modifier**. Un champ vide conserve la valeur enregistrée. Après le remplacement, SandRun se reconnecte au fournisseur avec la nouvelle valeur. Les exécuteurs déjà démarrés conservent l’ancien identifiant jusqu’à leur arrêt.

Vous ne pouvez supprimer une intégration que si aucun profil d’exécuteur ne l’utilise. Supprimez d’abord le profil. Si SandRun détient encore une session du fournisseur, la suppression échoue. Réessayez une fois les sessions terminées. Après la suppression, révoquez les identifiants auprès du fournisseur.

## Sécurité

L’agent et tout le code qu’il exécute se trouvent dans le bac à sable. Ils peuvent lire l’identifiant que SandRun fournit à l’exécuteur :

| Fournisseur | Identifiant dans le bac à sable | Identifiant conservé dans SandRun |
| ----------- | ------------------------------- | --------------------------------- |
| Cursor      | Clé API du compte de service    | —                                 |
| Devin       | Jeton de l’outpost              | Jeton API                         |

**Avertissement :** Pour Cursor et Devin, le code exécuté dans une session peut lire un identifiant qui permet aux processus de travail de se connecter à votre pool ou à votre outpost. Utilisez un compte de service et un outpost distincts pour SandRun, avec le minimum d’autorisations possible.

Une session a également accès à Internet et à tout le contenu de l’image.

## Étapes suivantes

- [Images d’exécuteur](/fr/guide/sandrun/images)
- [Profils d’exécuteur](/fr/guide/sandrun/profiles)
- [Sécurité et données](/fr/guide/sandrun/security)
