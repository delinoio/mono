# Delino CLI

[Téléchargez et vérifiez l’exécutable](/fr/guide/getting-started/downloads), puis ouvrez un nouveau terminal. Ces commandes ne nécessitent aucun identifiant :

```sh
delino version
delino help
delino ownsand help
delino sandcrew help
delino sandflow help
delino sandrun help
```

## Choisir la clé adaptée à la tâche

- Les [commandes OwnSand](/fr/guide/ownsand/cli#sign-in) utilisent une clé personnelle ou d’organisation définie dans `OWNSAND_API_KEY`. Définissez `OWNSAND_ORG` sur l’ID de l’organisation, et non sur le nom utilisé dans son URL. Testez la configuration avec `delino ownsand device list`.
- Les [commandes SandRun](/fr/guide/sandrun/cli) utilisent une clé personnelle définie dans `SANDRUN_API_KEY` pour les sessions de développement. Définissez `SANDRUN_ORG` sur l’ID de l’organisation. Testez la configuration avec `delino sandrun session profiles`. Utilisez la console pour les tâches d’administration.
- Les [commandes SandCrew](/fr/guide/sandcrew) utilisent `SANDCREW_API_KEY` et `SANDCREW_ORG`.
- Les [commandes SandFlow](/fr/guide/sandflow) utilisent `SANDFLOW_API_KEY` et `SANDFLOW_ORG`.
- Le [serveur MCP Delino](/fr/guide/sandrun/mcp) (`delino mcp`) sert Gateway (en lecture seule par défaut) et les services Sand configurés. Il utilise la clé API de chaque service (ou `delino login` pour les services Sand et les identifiants Gateway pour Gateway), et prend en charge `delino mcp install` pour enregistrer les clients compatibles.

Ne collez pas de clé dans une ligne de commande. [Saisissez-la sans l’afficher à l’écran](/fr/guide/getting-started/downloads#access) ou fournissez-la via le gestionnaire de secrets de votre système d’automatisation. La clé d’un produit n’autorise pas l’accès à un autre produit.

## Commandes communes

`delino login` nécessite un locataire et une application enregistrés. Les fichiers distribués ne contiennent aucune configuration d’enregistrement par défaut. Si un message d’erreur indique qu’il manque le point de terminaison du locataire ou l’ID de l’application, utilisez une clé ou [Delino Console](/fr/guide/getting-started/console).

Si vous disposez d’un locataire et d’une application Logto enregistrés, `DELINO_LOGTO_ENDPOINT` et `DELINO_LOGTO_APP_ID` déterminent l’enregistrement à utiliser. Suivez les instructions de `delino login` pour vous connecter dans le navigateur. `delino whoami` lit les informations de connexion enregistrées hors ligne. Cette commande ne vérifie ni les clés API ni vos droits d’accès actuels. `delino logout` supprime les informations de connexion enregistrées et tente de révoquer la session. Cette commande ne révoque pas les clés API. Révoquez-les dans le produit qui les a émises.

Pour les scripts, essayez `delino version --output json`. Les commandes communes acceptent les options `--output text` ou `--output json`, `--no-color`, `--verbose` et `--help` après le nom de la commande. Les résultats sont envoyés vers la sortie standard. Les invites, les avertissements et les erreurs sont envoyés vers la sortie d’erreur standard. Les codes de sortie sont 0 en cas de réussite, 1 en cas d’échec, 2 en cas d’utilisation incorrecte et 130 en cas d’interruption. Les commandes propres à chaque produit ont leurs propres options et codes de sortie.
