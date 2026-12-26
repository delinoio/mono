# Sessions d’agents

SandRun exécute des sessions cloud d’agents de programmation sur vos appareils. Le service d’agents du fournisseur garde le contrôle de la session et appelle le modèle. Les commandes, les modifications de fichiers et le dépôt se trouvent dans un bac à sable sur votre appareil.

SandRun prend en charge Claude Code, Cursor et Devin sur les systèmes invités Linux et macOS. OpenAI Codex n’est pas disponible : la console le répertorie, mais vous ne pouvez pas enregistrer de profil de runner pour ce fournisseur.

Si vous souhaitez permettre à un agent sur votre propre ordinateur d’utiliser un autre système, vous n’avez pas besoin de cette page. Utilisez le [serveur MCP](/fr/guide/sandrun/mcp).

## Prérequis par fournisseur

| Élément                       | Claude Code                                                                                                | Cursor                                                                      | Devin                                                                      |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| Fonctionnalité du fournisseur | [Environnements auto-hébergés](https://code.claude.com/docs/en/self-hosted-environments), en bêta publique | [Pools auto-hébergés](https://cursor.com/docs/cloud-agent/self-hosted/pool) | [Outposts](https://docs.devin.ai/cloud/outposts/overview)                  |
| Offre du fournisseur          | Team ou Enterprise                                                                                         | Enterprise                                                                  | Pro, Max ou Teams                                                          |
| Rôle chez le fournisseur      | Propriétaire                                                                                               | Administrateur de l’équipe                                                  | Administrateur du compte ou rôle avec le droit d’écriture sur les outposts |
| Identifiants pour SandRun     | Clé d’environnement                                                                                        | Clé API de compte de service                                                | Jeton API et jeton d’outpost                                               |
| Paramètre dans SandRun        | —                                                                                                          | Nom du pool                                                                 | Nom de l’outpost                                                           |
| Programme dans le runner      | `claude`                                                                                                   | `agent`                                                                     | `devin`                                                                    |

Les offres et les tarifs des fournisseurs peuvent changer. Consultez la documentation du fournisseur.

## Déroulement d’une session

1. Un utilisateur démarre une session chez le fournisseur et sélectionne votre environnement, votre pool ou votre outpost.
2. Le fournisseur informe SandRun qu’une session est en attente. SandRun crée une requête pour le profil de runner de l’intégration.
3. SandRun crée un bac à sable, installe le programme de l’agent s’il est absent et le lance pour cette seule session.
4. L’agent travaille jusqu’à ce que la session se termine ou reste inactive. Le programme se ferme alors, la requête passe à l’état **Terminée** avec le résultat **Exécutée avec succès**, et SandRun supprime le bac à sable.

**Avertissement :** Tout le contenu du bac à sable est perdu à la fin de la session. Demandez à l’agent de pousser ses modifications avant la fin de la session. Si un utilisateur reprend une ancienne session, celle-ci reçoit un nouveau bac à sable.

## Configurer une intégration

Les étapes sont les mêmes pour chaque fournisseur. Commencez par effectuer les préparatifs côté fournisseur, comme expliqué dans les sections ci-dessous.

1. Dans la [console SandRun](https://sandrun.delino.io), ouvrez **Intégrations** et sélectionnez **Créer une intégration d’agent**.
2. Sélectionnez le **Fournisseur**, saisissez un **Nom**, puis renseignez les identifiants et les paramètres. Sélectionnez **Créer l’intégration**.
3. Ouvrez **Profils de runner** et sélectionnez **Créer un profil de runner**. Définissez le **Type de charge de travail** sur **Session d’agent** et sélectionnez l’intégration dans **Intégration d’agent**. Utilisez une image qui contient les [outils pour ce fournisseur](/fr/guide/sandrun/images).
4. Démarrez une session chez le fournisseur. La page **Requêtes** affiche une requête de type **Session d’agent**.

SandRun n’accepte les sessions que si l’intégration dispose d’un profil de runner et que la liaison OwnSand est **Active**. Si une intégration possède plusieurs profils, toutes les sessions sont dirigées vers le profil le plus ancien. Pour utiliser des tailles ou des systèmes différents, créez un environnement, un pool ou un outpost pour chacun, ainsi qu’une intégration par environnement, pool ou outpost.

## Claude Code

Préparez Claude Code :

1. Un propriétaire de l’organisation Claude ouvre la [page des environnements cloud](https://claude.ai/admin-settings/cloud-environments) et active **Autoriser les environnements auto-hébergés**.
2. Sous **Environnements auto-hébergés**, sélectionnez **Nouveau** et saisissez un nom.
3. Sélectionnez **Copier la clé d’environnement**. Claude n’affiche la clé qu’une seule fois. Elle expire 365 jours après sa création.

Dans SandRun, créez une intégration avec le fournisseur Claude Code et la **Clé d’environnement**.

Pour démarrer une session, ouvrez [claude.ai/code](https://claude.ai/code) et sélectionnez votre environnement. Les sessions lancées depuis les applications mobiles et de bureau, les tâches planifiées et `claude --cloud` fonctionnent également.

**Dépôts.** Le runner clone le dépôt via HTTPS. SandRun ne fournit aucun identifiant Git au runner. Les dépôts publics fonctionnent sans configuration supplémentaire. Pour accéder à un dépôt privé ou pousser des modifications, l’image doit fournir un moyen d’authentification qui fonctionne sans intervention de l’utilisateur, par exemple un gestionnaire d’identifiants. Une identité Git doit également être configurée dans l’image :

```sh
git config --system user.name "Claude"
git config --system user.email "noreply@anthropic.com"
```

**Limites.**

- Claude Code ne prend pas en charge les systèmes invités Windows.
- Une requête de session est valide pendant 15 minutes. Si aucun runner n’est prêt dans ce délai, la requête se termine avec le résultat **Expirée** et Claude Code en envoie une nouvelle. Si cela se produit fréquemment, définissez un **Nombre de runners préchauffés** ou une priorité élevée.
- Après 30 minutes d’inactivité, le runner s’arrête. Le message suivant de l’utilisateur démarre un nouveau runner.
- Le runner s’arrête 5 minutes avant l’expiration de la **Durée de vie maximale** du profil, afin que la session puisse se poursuivre dans un nouveau runner.

## Cursor

La documentation de Cursor utilise également le nom Grok Build pour ce produit.

Préparez Cursor :

1. Un administrateur de l’équipe ouvre les paramètres des machines auto-hébergées dans le tableau de bord Cloud Agents et active **Activer les machines auto-hébergées**.
2. Créez un [compte de service](https://cursor.com/docs/account/enterprise/service-accounts) et une clé API pour ce compte. La clé doit disposer de l’autorisation d’exécuter des agents cloud. Les clés utilisateur et les clés personnelles ne fonctionnent pas.
3. Choisissez un nom pour le pool, par exemple `sandrun-linux`. Utilisez un pool sans dépôt associé, que Cursor appelle un « any-repo pool ». Si le pool n’existe pas encore, le premier worker le crée. Pour l’enregistrer à l’avance, utilisez l’API Cloud Agents.

Dans SandRun, créez une intégration avec le fournisseur Cursor, la **Clé API du compte de service** et le **Nom du pool auto-hébergé Cursor**.

SandRun conserve la clé API. Il fournit à chaque worker un jeton de session qui ne fonctionne que pour la session de ce worker. Si vous installez vous-même la CLI Cursor dans l’image, utilisez une version qui prend en charge l’option `--auth-token-file`.

Pour démarrer une session, sélectionnez le pool dans l’application web Cloud Agents. Dans Slack, ajoutez `pool=<pool-name>` au message destiné à l’agent. Si un administrateur a restreint l’accès au pool à une liste d’utilisateurs, ajoutez le compte de service de SandRun à cette liste.

**Dépôts.** L’agent démarre dans le répertoire personnel, sans dépôt. SandRun n’active pas le clonage automatique de Cursor. L’agent doit cloner lui-même le dépôt ; l’image doit donc fournir des identifiants Git pour les dépôts privés. Vous pouvez placer une règle Cursor contenant les instructions de clonage dans `~/.cursor/rules` dans l’image.

**Limites.**

- À la fin d’une session, le worker attend le message suivant pendant 10 minutes, puis s’arrête.
- Un compte de service Cursor peut surveiller au maximum 4 pools. Utilisez un autre compte de service pour les intégrations supplémentaires.
- Lorsque SandRun met fin à une requête en attente, par exemple lorsque le délai d’attente maximal dans la file est atteint, l’utilisateur voit un message d’erreur dans la session Cursor.

## Devin

Préparez Devin :

1. Dans l’[application Devin](https://app.devin.ai), ouvrez **Paramètres**, **Environnement**, puis **Outposts**, et sélectionnez **Créer un outpost**. Saisissez un nom et sélectionnez la plateforme de votre profil de runner : Linux ou macOS.
2. Copiez le jeton d’outpost. Devin ne l’affiche qu’une seule fois.
3. Créez un utilisateur de service disposant de l’autorisation **Écriture sur les outposts**, ainsi qu’un jeton API pour cet utilisateur. SandRun utilise ce jeton pour recevoir les sessions.

Dans SandRun, créez une intégration avec le fournisseur Devin, le **Jeton API**, le **Jeton d’outpost** et le **Nom de l’outpost Devin**.

Pour démarrer une session, ouvrez **Configuration**, puis **Environnement virtuel** dans une nouvelle session et sélectionnez l’outpost. Dans Slack, utilisez `!outpost <name>`. L’outpost doit être partagé.

**Dépôts.** Devin utilise le répertoire `repos` du répertoire personnel et clone les dépôts manquants. Pour accélérer le démarrage, clonez les dépôts volumineux dans `/root/repos` pour une image Linux ou dans `/var/root/repos` pour une image macOS. Pour les dépôts privés, l’image doit fournir les identifiants Git.

**Limites.**

- La plateforme de l’outpost doit correspondre au système invité du profil.
- SandRun se connecte à `api.devin.ai`. Il ne prend pas en charge les déploiements dédiés de Devin qui utilisent une autre adresse.
- Les fonctionnalités de navigation nécessitent Chrome ou Chromium dans l’image, et les enregistrements d’écran nécessitent `ffmpeg`.

## Modifier ou supprimer une intégration

Pour remplacer un identifiant, ouvrez **Intégrations** et sélectionnez **Modifier**. Un champ vide conserve la valeur enregistrée. Après le remplacement, SandRun se reconnecte au fournisseur avec la nouvelle valeur. Les runners déjà démarrés conservent l’ancien identifiant jusqu’à leur arrêt.

Vous ne pouvez supprimer une intégration que si aucun profil de runner ne l’utilise. Supprimez d’abord le profil. Si SandRun détient encore une session du fournisseur, la suppression échoue. Réessayez une fois les sessions terminées. Après la suppression, révoquez les identifiants chez le fournisseur.

## Sécurité

L’agent et tout le code qu’il exécute se trouvent dans le bac à sable. Ils peuvent lire l’identifiant que SandRun fournit au runner :

| Fournisseur | Identifiant dans le bac à sable       | Identifiant conservé dans SandRun |
| ----------- | ------------------------------------- | --------------------------------- |
| Claude Code | Un identifiant propre à cette session | Clé d’environnement               |
| Cursor      | Un identifiant propre à cette session | La clé API du compte de service   |
| Devin       | Le jeton d’outpost                    | Jeton API                         |

**Avertissement :** Pour Devin, le code exécuté dans une session peut lire un identifiant qui permet de connecter des workers à votre outpost. Utilisez un outpost distinct pour SandRun, avec le minimum d’autorisations possible.

Une session a également accès à Internet et à tout le contenu de l’image.

## Étapes suivantes

- [Images de runner](/fr/guide/sandrun/images)
- [Profils de runner](/fr/guide/sandrun/profiles)
- [Sécurité et données](/fr/guide/sandrun/security)
