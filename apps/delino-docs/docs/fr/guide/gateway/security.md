# Sécurité et données

Cette page décrit les données que la passerelle stocke, celles qui en sortent et la procédure de remplacement de chaque identifiant d’accès.

## Données stockées par la passerelle

L’état se trouve dans la table PostgreSQL `delino_gateway_state`. La table `delino_gateway_documents` contient une copie du catalogue public de models.dev. La passerelle chiffre le contenu avec AES-256-GCM et la clé d’installation avant de l’écrire dans la base de données. Un administrateur de base de données qui ne dispose pas de `MASTER_KEY` ne peut pas le lire.

| Données                                                                                    | Mode de stockage                                         | Durée de conservation                                |
| ------------------------------------------------------------------------------------------ | -------------------------------------------------------- | ---------------------------------------------------- |
| Configuration, organisations, adresses e-mail et rôles                                     | Chiffrés avec l’état                                     | Jusqu’à modification                                 |
| Mots de passe                                                                              | Hachage PBKDF2-SHA256 avec 600 000 itérations            | Jusqu’à réinitialisation                             |
| Clés de fournisseur                                                                        | Chiffrées une seconde fois pour chaque espace de travail | Jusqu’à révocation                                   |
| Vos propres comptes : forfait, utilisation et votre déclaration que le compte est le vôtre | Chiffrés avec l’état                                     | Jusqu’à la suppression du compte                     |
| Clés virtuelles, sessions, jetons de service et jetons à usage unique                      | Empreinte SHA-256 uniquement                             | Clés : conservation permanente. Sessions : 12 heures |
| Détails des requêtes : route, statut, durées, jetons et coût                               | Chiffrés avec l’état                                     | 30 jours                                             |
| Relevés d’utilisation avec étiquettes et identifiants clients                              | Chiffrés avec l’état                                     | 365 jours                                            |
| Journal d’audit                                                                            | Chiffré avec l’état                                      | 365 jours                                            |
| Identifiants des fichiers, lots, vidéos et réponses stockées                               | Chiffrés avec l’état                                     | Jusqu’à expiration ou suppression                    |

Les [paramètres](/fr/guide/gateway/settings) permettent de modifier les durées de conservation.

## Données que la passerelle ne stocke pas

- La passerelle ne stocke ni les prompts, ni les réponses, ni les fichiers, ni les arguments des outils. La seule exception est le [cache des résultats](/fr/guide/gateway/configuration#cache), désactivé par défaut, qui stocke les réponses chiffrées.
- Les journaux, les métriques et les traces contiennent des identifiants de requête, des codes et des durées. Ils ne contiennent ni les contenus, ni les jetons, ni les messages d’erreur des fournisseurs.
- La passerelle n’envoie aucune donnée de télémétrie à Delino.

Les étiquettes, les identifiants clients et les identifiants de session proviennent de vos applications. N’y incluez pas de données personnelles ni de secrets. Seule l’empreinte d’un identifiant de session est stockée.

## Données qui sortent de la passerelle

| Destination                                          | Données                                                                                                                                                                      |
| ---------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Fournisseur de modèles                               | Le corps de la requête, quelques [en-têtes de protocole](/fr/guide/gateway/inference-api#request-headers) et la clé du fournisseur.                                          |
| Second fournisseur de modèles                        | Une copie de certaines requêtes, uniquement si le [trafic miroir](/fr/guide/gateway/configuration#shadow) est activé.                                                        |
| Coffres de secrets                                   | Les demandes d’accès aux secrets enregistrés et les clés virtuelles renouvelées.                                                                                             |
| models.dev                                           | Une fois par jour, une requête pour le catalogue public de modèles, sans données sur votre installation. [`MODELS_DEV_URL`](/fr/guide/gateway/settings) permet de l’arrêter. |
| API d’utilisation d’OpenCode Go et de MiniMax M Plan | Des requêtes avec votre clé de fournisseur pour connaître l’utilisation du forfait, uniquement pour vos [propres comptes](/fr/guide/gateway/account-pools#windows).          |
| Webhooks                                             | Les données des événements : identifiant de l’espace de travail, périmètre, règle et valeurs numériques.                                                                     |
| Collecteur OTLP                                      | Un span contenant l’identifiant de la requête pour chaque requête.                                                                                                           |
| Gateway Cloud, Hybrid                                | La politique publiée, le statut et les totaux horaires. Consultez [la liste](/fr/guide/gateway/cloud#hybrid-data).                                                           |

Le fournisseur traite les données d’entrée selon ses propres conditions et durées de conservation. Vérifiez-les avant de lui envoyer des données clients. Une règle d’accès relative aux [régions et à la conservation](/fr/guide/gateway/policies#access) compare uniquement les valeurs que vous avez saisies.

Avec l’[inférence hébergée](/fr/guide/gateway/cloud#hosted), les requêtes transitent par les serveurs de Delino. Les mêmes règles de stockage s’y appliquent et Delino conserve la clé d’installation.

## Protection de la passerelle

- Les clés virtuelles et les jetons de gestion sont distincts. Une application disposant d’une clé virtuelle ne peut ni lire ni modifier la configuration.
- Si un tarif ou une fonctionnalité est inconnu, si un modèle n’est plus à jour ou si une autorisation manque, la passerelle refuse la requête au lieu d’effectuer l’appel.
- La passerelle n’envoie une clé de fournisseur qu’à l’URL de base enregistrée et ne suit pas les redirections.
- L’un de vos [propres comptes](/fr/guide/gateway/account-pools#rules) ne répond qu’aux clés virtuelles de son propriétaire. Un administrateur ne peut pas l’utiliser.
- Un agent d’IA qui utilise le [serveur MCP](/fr/guide/gateway/ai-agents) ne reçoit jamais de clé de fournisseur.
- La console conserve la session dans un cookie que les scripts ne peuvent pas lire (`HttpOnly`, `SameSite=Strict` et `Secure` sous HTTPS). Elle n’utilise aucun serveur externe.
- Le blocage ou l’autorisation d’un appel d’outil ne concerne que la requête adressée au modèle. Le programme qui exécute l’outil doit vérifier à nouveau l’autorisation.

Vous êtes responsable de la configuration de TLS, de la restriction de l’accès à `/metrics`, des accès à la base de données et du gestionnaire de secrets. Consultez la page [Déploiement](/fr/guide/gateway/deployment).

## Remplacer un identifiant d’accès {#rotate}

| Identifiant d’accès                           | Préfixe              | Procédure de remplacement                                                                                                              |
| --------------------------------------------- | -------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| Clé virtuelle                                 | `dgv_`               | [Renouvelez la clé](/fr/guide/gateway/virtual-keys#rotate), avec une période de chevauchement si nécessaire.                           |
| Clé éphémère                                  | `dge_`               | Révoquez-la et émettez-en une nouvelle.                                                                                                |
| Clé de fournisseur                            | Celui du fournisseur | [Enregistrez un nouveau secret](/fr/guide/gateway/providers#rotate) sous le même nom.                                                  |
| Clé de fournisseur de votre propre compte     | Celui du fournisseur | `delino-gateway account reconnect`. Consultez [Pools de vos propres comptes](/fr/guide/gateway/account-pools#manage).                  |
| Jeton de compte de service                    | `dgsa_`              | Créez un compte de service et révoquez l’ancien.                                                                                       |
| Session personnelle                           | `dgs_`               | Révoquez-la dans **Mes sessions**, puis reconnectez-vous.                                                                              |
| Mot de passe                                  | Aucun                | Le propriétaire de l’installation [crée un jeton de récupération](/fr/guide/gateway/access).                                           |
| Jeton et clé de signature de Hybrid           | `dgh_`               | `delino-gateway cloud rotate`. Consultez [Gateway Cloud](/fr/guide/gateway/cloud#hybrid).                                              |
| Secret de webhook, jeton de coffre de secrets | Aucun                | Modifiez le paramètre sur chaque processus, puis redémarrez la passerelle.                                                             |
| Mot de passe de la base de données            | Aucun                | Modifiez-le dans PostgreSQL et dans `DATABASE_URL`, puis redémarrez la passerelle.                                                     |
| Clé d’installation `MASTER_KEY`               | Aucun                | Elle ne peut pas être remplacée. Créez une installation et [transférez les espaces de travail](/fr/guide/gateway/backup-upgrade#move). |

## En cas de divulgation d’un identifiant d’accès

1. Révoquez-le immédiatement. S’il s’agit d’une clé de fournisseur, révoquez-la d’abord auprès du fournisseur.
2. Ouvrez **Santé**, puis **Journal d’audit**, et recherchez les opérations que vous ne reconnaissez pas. Pour une clé virtuelle, examinez les requêtes effectuées avec cette clé et leur coût.
3. Si une exécution d’agent a utilisé cet identifiant, [arrêtez l’exécution](/fr/guide/gateway/agent-runs#stop) ainsi que le processus associé.
4. Émettez un nouvel identifiant d’accès en lui attribuant uniquement les autorisations et les limites dont il a besoin.

Si `MASTER_KEY` et une copie de la base de données sont divulguées ensemble, un tiers peut lire toutes les clés de fournisseur et l’intégralité de l’état. Révoquez toutes les clés de fournisseur et créez une nouvelle installation.

## Signaler un problème de sécurité

Ne signalez pas un problème de sécurité en public. [Envoyez un signalement privé sur GitHub](https://github.com/delinoio/mono/security/advisories/new).

## Étapes suivantes

- La page [Utilisateurs et accès](/fr/guide/gateway/access) décrit les rôles et les comptes de service.
- La page [Déploiement](/fr/guide/gateway/deployment) propose une liste de vérification pour la mise en production.
