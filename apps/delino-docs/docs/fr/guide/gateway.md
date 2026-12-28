# Delino Gateway

Delino Gateway est une passerelle d’IA auto-hébergée. Vos applications envoient leurs requêtes aux modèles via un point de terminaison unique, avec une clé et un nom de modèle que vous définissez. La passerelle sélectionne le fournisseur, ajoute ses identifiants, applique vos limites et enregistre le coût.

**Delino Gateway est disponible en version préliminaire de développement.** Les interfaces peuvent changer d’une version à l’autre. Commencez avec un fournisseur simulé et définissez des limites avant d’utiliser un fournisseur payant.

## À qui s’adresse Delino Gateway ?

- **Les développeurs d’applications** appellent un point de terminaison unique avec le SDK d’OpenAI, d’Anthropic ou de Gemini. Ils n’ont pas à gérer les identifiants des fournisseurs.
- **Les équipes plateforme** changent le modèle, le fournisseur ou les identifiants associés à un nom, sans modifier les applications.
- **Les responsables budgétaires** définissent des limites pour un espace de travail, un client, une clé ou une exécution d’agent et consultent le coût de chaque requête.
- **Les abonnés** utilisent plusieurs de leurs propres abonnements d’IA avec un seul nom de modèle et voient ce qu’il reste dans chacun d’eux.

## Fonctionnement

Un seul exécutable, `delino-gateway`, contient le serveur, la console web et l’outil en ligne de commande. Il conserve son état dans PostgreSQL.

1. Une application envoie une requête avec une clé virtuelle et le nom d’un alias.
2. La passerelle vérifie la clé, les politiques et les budgets.
3. Elle sélectionne une route de l’alias et envoie la requête au fournisseur dans son format d’origine.
4. Si le fournisseur échoue avant le début de la réponse, la passerelle peut essayer la route suivante.
5. La passerelle renvoie la réponse et enregistre les tentatives, les jetons et le coût. Elle ne stocke ni le prompt ni la réponse, sauf si vous activez le cache des résultats.

La passerelle transmet les requêtes dans le format natif du fournisseur. Elle ne convertit pas une requête OpenAI en requête Anthropic ou Gemini.

## Concepts

| Concept                | Signification                                                                                                                                             |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Installation**       | Une base de données avec sa clé d’installation. Un ou plusieurs processus de la passerelle l’utilisent.                                                   |
| **Organisation**       | Le niveau supérieur de gestion des accès. Elle contient des équipes.                                                                                      |
| **Équipe**             | Un groupe de personnes ayant des rôles. Elle contient des espaces de travail.                                                                             |
| **Espace de travail**  | L’unité de configuration. Les fournisseurs, les alias, les clés, les politiques et les données d’utilisation appartiennent chacun à un espace de travail. |
| **Fournisseur**        | Un point de terminaison d’API en amont et les chemins d’API que vous autorisez. Un fournisseur simulé ne nécessite aucun compte et n’entraîne aucun coût. |
| **Clé du fournisseur** | L’identifiant d’un compte auprès d’un fournisseur en amont. Il reste dans la passerelle.                                                                  |
| **Alias**              | Le nom du modèle que les applications envoient. Il possède une ou plusieurs routes.                                                                       |
| **Route**              | Un fournisseur, une clé de fournisseur et un modèle en amont, avec son tarif et ses fonctionnalités.                                                      |
| **Pool**               | Plusieurs comptes de fournisseur d’une même personne. Une route peut utiliser un pool au lieu d’une seule clé de fournisseur.                             |
| **Clé virtuelle**      | Le jeton qu’une application utilise pour l’inférence. Il fonctionne dans un seul espace de travail.                                                       |
| **Politique**          | Des règles d’accès, des limites et des règles de contenu pour un espace de travail, une clé virtuelle ou un client.                                       |
| **Exécution**          | Une exécution donnée d’un agent. Les requêtes portant son identifiant partagent ses limites, et vous pouvez l’arrêter.                                    |

Un jeton d’inférence et un jeton de gestion sont distincts. Une clé virtuelle ne permet pas de modifier la configuration. Une session personnelle ou un compte de service ne permet pas d’envoyer de requêtes d’inférence.

## Plateformes prises en charge

- Les versions publiées comprennent des exécutables Linux pour `amd64` et `arm64`, ainsi qu’une image de conteneur pour les deux architectures.
- Pour les autres systèmes, [compilez la passerelle à partir du code source](/fr/guide/gateway/installation#build).
- La passerelle nécessite une base de données PostgreSQL.

## Limites actuelles

- L’installation conserve son état dans une seule ligne chiffrée de la base de données. Les opérations d’écriture s’exécutent une par une, et chacune prend plus de temps à mesure que les données conservées augmentent. Testez la passerelle avec votre propre charge et vos paramètres de conservation des données avant de l’utiliser en production.
- `GET /v1/models` renvoie la liste des modèles d’un seul fournisseur, et non celle de vos alias.
- Un fournisseur simulé ne prend pas en charge les connexions Realtime.
- Dans la version 0.7.1 et les versions antérieures, après trois échecs consécutifs, la passerelle ne réutilise un modèle qu’après un contrôle d’état réussi. Ces contrôles sont désactivés par défaut. Consultez [État de santé et rétablissement](/fr/guide/gateway/routing#health).
- La compatibilité avec les versions antérieures n’est pas garantie.

## Trouver la page adaptée à votre tâche

Configurer la passerelle :

- [Installer la passerelle](/fr/guide/gateway/installation) ou utiliser [Docker Compose](/fr/guide/gateway/docker-compose)
- [Démarrage rapide](/fr/guide/gateway/quickstart) : d’une base de données vide à la première requête, sans compte fournisseur
- [Fournisseurs et clés](/fr/guide/gateway/providers) : connecter un fournisseur réel
- [Alias et routage](/fr/guide/gateway/routing) : tarifs, basculement, état et règles de routage
- [Pools de vos propres comptes](/fr/guide/gateway/account-pools) : plusieurs abonnements derrière un seul alias

Accorder des accès et définir des limites :

- [Clés virtuelles](/fr/guide/gateway/virtual-keys)
- [Politiques et budgets](/fr/guide/gateway/policies)
- [Utilisateurs et accès](/fr/guide/gateway/access)
- [Exécutions d’agents](/fr/guide/gateway/agent-runs)

Utiliser et surveiller la passerelle :

- [Connecter une application](/fr/guide/gateway/applications) ou un agent de programmation tel que Claude Code, Codex ou OpenCode
- [API d’inférence](/fr/guide/gateway/inference-api)
- [Utilisation et coûts](/fr/guide/gateway/usage)
- [Requêtes et surveillance](/fr/guide/gateway/monitoring)

Exploiter la passerelle :

- [Exploiter avec un agent d’IA](/fr/guide/gateway/ai-agents) : serveur MCP, autorisations et approbations
- [Configuration de l’espace de travail](/fr/guide/gateway/configuration) : YAML, retour arrière, cache et trafic miroir
- [Déploiement](/fr/guide/gateway/deployment)
- [Sauvegarde et mise à niveau](/fr/guide/gateway/backup-upgrade)
- [Sécurité et données](/fr/guide/gateway/security)
- [Dépannage](/fr/guide/gateway/troubleshooting)

Trouver une information précise :

- [Référence des commandes](/fr/guide/gateway/cli)
- [Référence des paramètres](/fr/guide/gateway/settings)

## Gateway Cloud

[Gateway Cloud](/fr/guide/gateway/cloud) est une version préliminaire hébergée. Delino peut exploiter la passerelle pour vous, ou vous pouvez gérer la politique de votre propre installation depuis le cloud.

## Licence

Delino Gateway est distribué sous licence Apache 2.0. Le [code source](https://github.com/delinoio/mono/tree/main/oss-servers/gateway) est public.
