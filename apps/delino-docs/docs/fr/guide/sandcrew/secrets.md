# Identifiants et secrets

Un identifiant de fournisseur permet à l’agent d’utiliser un modèle. Les secrets de session sont des variables d’environnement facultatives destinées à d’autres services. N’utilisez ni l’un ni les autres pour stocker une valeur que le code exécuté dans le bac à sable ne doit pas pouvoir lire.

## Choisir un identifiant de fournisseur

Dans l’organisation concernée, ouvrez **Paramètres** → **Vos identifiants de fournisseurs**. Sélectionnez **Configurer** pour le fournisseur souhaité, choisissez le type d’identifiant et enregistrez la valeur.

- **Claude Code :** fournissez une clé API ou le jeton obtenu avec `claude setup-token`.
- **OpenAI Codex :** fournissez une clé API ou choisissez un fichier `auth.json`. Le fichier doit contenir un objet JSON de 64 Kio maximum. Un JSON valide ne garantit pas que le fournisseur acceptera la connexion.

Votre identifiant est prioritaire sur celui de l’organisation pour ce fournisseur. Si vous supprimez le vôtre, les nouvelles sessions utilisent l’identifiant partagé s’il est utilisable. Les propriétaires et les administrateurs de SandCrew peuvent définir un identifiant par fournisseur dans **Paramètres de l’organisation**. Ne partagez un identifiant que si vous faites confiance à tous les membres qui peuvent l’utiliser.

Pour OpenAI Codex, une organisation peut partager une clé API. Vous pouvez utiliser un fichier de connexion `auth.json` dans **Vos identifiants de fournisseurs**. Si votre organisation partageait auparavant un fichier `auth.json`, ajoutez votre propre identifiant Codex avant de démarrer une nouvelle session. Les propriétaires et les administrateurs de SandCrew peuvent supprimer l’ancien fichier dans **Paramètres de l’organisation** ou le remplacer par une clé API. Les sessions déjà démarrées conservent le fichier qu’elles ont reçu.

SandCrew n’affiche plus les valeurs une fois enregistrées. Utilisez **Remplacer** pour modifier une valeur. La modification d’un identifiant de fournisseur ne révoque pas celui qu’une session en cours a reçu. En cas de fuite, révoquez-le auprès du fournisseur et remplacez-le avant de démarrer une nouvelle session.

## Transmettre un secret à une seule session

1. Dans **Paramètres** → **Secrets de session**, sélectionnez **Ajouter un secret**. Choisissez un nom tel que `PROJECT_READ_TOKEN` et collez une valeur à durée de validité courte qui n’accorde que les droits d’accès nécessaires à la tâche.
2. Dans **Nouvelle session**, sélectionnez le secret. Aucun secret n’est sélectionné par défaut. Désignez la variable par son nom dans votre requête. Ne collez pas sa valeur dans la conversation et ne demandez pas à l’agent de l’afficher.
3. Une fois la tâche terminée, révoquez la valeur à la source. Supprimez le secret enregistré si vous n’en avez plus besoin. Si le processus de l’agent doit redémarrer à la reprise de la session, il reçoit les valeurs actuelles des secrets sélectionnés et ignore ceux qui ont été supprimés.

Vous pouvez enregistrer 100 secrets par organisation pour votre usage personnel. Les noms doivent être uniques et comporter de 1 à 128 caractères ASCII parmi les lettres, les chiffres et les traits de soulignement. Ne commencez pas un nom par un chiffre ou par `SANDCREW_` et n’utilisez pas de variable réservée à l’agent. Chaque valeur est limitée à 32 Kio et ne doit contenir aucun caractère NUL. La taille cumulée des noms et des valeurs des secrets sélectionnés est limitée à 192 Kio. Si la requête de lancement complète dépasse 256 Kio, sélectionnez moins de secrets ou choisissez des secrets plus petits.
