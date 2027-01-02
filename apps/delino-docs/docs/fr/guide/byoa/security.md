# Sécurité et données

Cette page décrit ce qu’un agent peut faire, qui peut modifier la politique, ce que BYOA stocke et quelles données quittent la machine de l’utilisateur.

## Un agent s’exécute avec les droits de l’utilisateur

- Le répertoire de travail n’est pas un bac à sable. Un agent peut lire et modifier tous les fichiers que l’utilisateur peut lire et modifier, y compris en dehors de ce répertoire.
- Les demandes d’autorisation dépendent de l’agent. [Chaque agent effectue certaines actions sans demander d’autorisation](/fr/guide/byoa/agents#permissions), et les règles définies dans les paramètres de l’utilisateur peuvent en autoriser d’autres.
- Un agent charge la configuration du projet dans le répertoire de travail, par exemple les hooks, les instructions et les serveurs d’outils. Un projet créé par une autre personne peut donc modifier le comportement de l’agent. N’ouvrez que des projets auxquels vous faites confiance.
- L’approbation automatique supprime les demandes de confirmation. Dans le cas de Codex, elle désactive également son bac à sable.

Si vous devez exécuter un agent sur du contenu auquel vous ne faites pas confiance, utilisez une machine virtuelle, par exemple un bac à sable [OwnSand](/fr/guide/ownsand).

## Périmètre de sécurité dans une application

| Composant     | Peut                                                                                                                                                                     | Ne peut pas                                                                          |
| ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------ |
| Code Rust     | Choisir l’exécutable `byoa`, les exécutables des agents et les répertoires autorisés. Activer l’approbation automatique ou les options de règles permanentes de Codex.   | Le code Rust est considéré comme fiable. BYOA ne lui impose aucune restriction.      |
| Contenu web   | Lister les agents, se connecter et se déconnecter, lancer des exécutions dans les répertoires autorisés, répondre aux demandes d’autorisation et annuler des exécutions. | Choisir un exécutable, ses arguments ou son environnement, ou modifier la politique. |
| Autre fenêtre | Utiliser sa propre connexion si elle dispose de l’autorisation `byoa:default`.                                                                                           | Utiliser la connexion de la première fenêtre.                                        |

`byoa` vérifie à nouveau la politique à chaque exécution. La connexion utilise uniquement stdin et stdout. BYOA n’ouvre aucun port réseau.

Le contenu web répond aux demandes d’autorisation. Du code injecté dans le contenu web peut sélectionner toute option proposée par BYOA. BYOA propose les options de règles permanentes de Codex uniquement si l’application hôte en Rust appelle `allow_codex_persistent_rules()`. Un script injecté peut alors approuver un préfixe de commandes de manière permanente. La règle enregistrée s’applique à toutes les sessions et à tous les projets Codex, y compris aux commandes qui comportent des arguments supplémentaires. Elle reste valide après la fin de l’exécution et la fermeture de l’application. Protégez votre contenu web comme vous protégez votre code Rust.

- Ne chargez aucun contenu distant dans une fenêtre disposant de l’autorisation `byoa:default`.
- Définissez une politique de sécurité du contenu (CSP).
- Affichez le texte d’un agent en tant que texte brut. Si vous effectuez le rendu de Markdown, n’autorisez pas le HTML brut.
- Ne laissez pas le contenu web transmettre un chemin que votre code Rust autoriserait ensuite.

## Connexions et identifiants

- La connexion s’effectue dans le programme du fournisseur. L’agent stocke ses identifiants dans son propre espace de stockage.
- BYOA ne lit, ne stocke, ne renvoie et ne consigne jamais de jeton ni de clé API. Aucun message ne comporte de champ destiné aux identifiants.
- La page de connexion et le code d’appareil sont transmis à l’interface utilisateur, car l’utilisateur en a besoin. Ne les consignez pas dans les journaux.
- BYOA utilise la session de connexion existante de l’agent. Une déconnexion dans votre application entraîne une déconnexion dans tous les programmes.

Pour remplacer un identifiant, déconnectez-vous puis reconnectez-vous avec BYOA ou avec l’agent. Pour remplacer une clé API, modifiez-la dans la configuration de l’agent. Si vous soupçonnez qu’un identifiant a été divulgué, révoquez-le dans votre compte auprès du fournisseur.

## Données stockées

| Données                                       | Emplacement                           |
| --------------------------------------------- | ------------------------------------- |
| Identifiants, paramètres et règles de l’agent | Répertoires de l’agent                |
| Sessions avec les invites et les réponses     | Répertoires de l’agent                |
| Agent sélectionné et identifiants de session  | Votre application, si elle les stocke |
| Données de BYOA                               | Aucune                                |

Pour supprimer une session, utilisez l’agent.

## Données qui quittent la machine

- L’agent envoie les invites, le contenu des fichiers et les sorties des commandes à son fournisseur de modèles. Les conditions de ce fournisseur et les paramètres de gestion des données définis par l’utilisateur auprès de celui-ci s’appliquent.
- `byoa` lui-même n’établit aucune connexion réseau. Delino ne reçoit ni invites, ni données d’utilisation, ni rapports d’erreur.
- L’agent peut utiliser le réseau pour ses propres besoins, par exemple pour les mises à jour, les recherches sur le web et les serveurs d’outils.

## Journaux

`byoa` écrit ses journaux uniquement sur stderr. Dans une application Tauri, le plugin transmet les lignes à votre abonné `tracing`.

Le journal contient les identifiants des requêtes, les noms des requêtes et des agents, les codes d’erreur, les durées, les identifiants des processus, les codes de sortie, les versions des agents ainsi que le nom et la version de votre application. Il ne contient ni invites, ni réponses, ni commandes, ni chemins, ni noms de compte, ni pages de connexion, ni identifiants de connexion.

`byoa` ignore la sortie stderr de l’agent, car elle peut contenir des invites et des chemins.

## Vérifier un téléchargement

Chaque version est accompagnée d’un fichier `SHA256SUMS`. Les exécutables macOS sont signés et notariés. Les exécutables Windows ne sont pas signés : comparez donc leur somme de contrôle à celle du fichier :

```powershell
(Get-FileHash .\byoa-windows-amd64.exe -Algorithm SHA256).Hash
```

Les paquets npm disposent d’informations de provenance que vous pouvez vérifier avec `npm audit signatures`.

## Liste de contrôle avant publication

- `command_path` désigne l’exécutable `byoa` que vous distribuez.
- La politique n’autorise que les répertoires sélectionnés par l’utilisateur.
- L’approbation automatique est désactivée ou l’utilisateur doit l’activer lui-même et voit un avertissement.
- Si la politique Rust active les options de règles permanentes de Codex, affichez la portée complète de chaque règle avant l’approbation.
- `byoa:default` figure uniquement dans la capacité des fenêtres qui affichent votre propre contenu.
- L’application explique que l’agent utilise le forfait de l’utilisateur.
- Le paquet de distribution contient les [fichiers de licence](/fr/guide/byoa/distribution#configure-the-bundle).
- Vous avez lu les [conditions du fournisseur](/fr/guide/byoa/agents#vendor-terms) de chaque agent.

## Signaler un problème de sécurité

Ne signalez pas un problème de sécurité en public. [Envoyez un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).
