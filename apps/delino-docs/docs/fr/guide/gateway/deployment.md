# Déploiement

Cette page décrit la configuration d’un serveur pour une équipe : TLS, le réseau, le gestionnaire de services, les réplicas et la surveillance du processus. Commencez par suivre les étapes de la page [Installation](/fr/guide/gateway/installation).

## Prérequis

- Une base de données PostgreSQL réservée à la passerelle. Si la base de données se trouve sur un autre hôte, utilisez TLS avec vérification du certificat : ajoutez `sslmode=verify-full` à `DATABASE_URL`.
- Un proxy inverse ou un répartiteur de charge qui assure la terminaison TLS. La passerelle elle-même ne prend en charge que HTTP.
- Un gestionnaire de secrets pour `MASTER_KEY`, le mot de passe de la base de données et les jetons des intégrations.

## Placer TLS devant la passerelle {#tls}

Par défaut, la passerelle écoute sur `127.0.0.1:8080`, ce qui permet à un proxy sur le même hôte de la joindre. Si le proxy se trouve sur un autre hôte, définissez `ADDR`, par exemple sur `:8080`, et n’autorisez que le proxy dans votre pare-feu.

N’exposez que les chemins suivants :

| Chemin                                  | Utilisateurs                                                                                    |
| --------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `/v1/`, `/v1beta/`, `/api/v1/`          | Applications                                                                                    |
| `/`, `/console/`                        | Utilisateurs de la console                                                                      |
| `/delino.gateway.v1.ManagementService/` | La console, la CLI et les comptes de service                                                    |
| `/status`                               | Tout le monde, si vous [publiez un état du service](/fr/guide/gateway/monitoring#public-status) |
| `/llms.txt`                             | Agents d’IA. Un texte public fixe, sans données sur votre installation                          |

Gardez `/metrics`, `/livez` et `/readyz` privés. Ils ne nécessitent aucune authentification.

Cet exemple utilise Caddy. Il obtient un certificat et n’expose pas les chemins privés :

```text
gateway.example.org {
  @private path /metrics /livez /readyz
  respond @private 404
  reverse_proxy 127.0.0.1:8080
}
```

Configurez le proxy selon les règles suivantes :

- Ne mettez pas les réponses en mémoire tampon. Les flux doivent parvenir immédiatement au client. Autorisez les connexions WebSocket si vous utilisez Realtime.
- Définissez des délais d’expiration du proxy supérieurs au [délai d’expiration de la passerelle](/fr/guide/gateway/inference-api#limits).
- Autorisez les corps de requête jusqu’à 64 Mio si vos applications envoient des fichiers ou des images.
- Ne consignez pas les corps, les chaînes de requête ni les en-têtes `Authorization`, `X-Api-Key` et `X-Goog-Api-Key` dans les journaux.
- Si vous devez restreindre les réseaux clients, faites-le au niveau du proxy. Les règles d’adresse IP pour l’inférence utilisent [l’adresse du proxy](/fr/guide/gateway/policies#access).

Dans les versions ultérieures à la 0.7.4, pour la connexion par mot de passe, l’acceptation d’une invitation et la récupération du mot de passe, la passerelle compte les tentatives par adresse e-mail ou jeton, ainsi que par adresse IP du client. Par défaut, elle ne compte pas les tentatives par adresse IP pour les connexions de bouclage. Si votre proxy atteint la passerelle par une connexion autre que de bouclage, par exemple depuis l’hôte d’une installation Docker Compose, définissez `TRUSTED_PROXY=true`. Sinon, tous les utilisateurs du proxy partagent la limite de son adresse IP. Autorisez uniquement le proxy de confiance à accéder à l’adresse d’écoute de la passerelle. Configurez le proxy pour que la dernière entrée de `X-Forwarded-For` contienne l’adresse IP vérifiée du client.

L’API de gestion et l’API d’inférence peuvent utiliser des noms d’hôte ou des réseaux différents. Par exemple, exposez les chemins d’inférence à vos applications et les autres chemins uniquement sur le réseau de vos bureaux.

La passerelle a besoin de connexions HTTPS sortantes vers les fournisseurs, ainsi que vers les coffres de secrets, les webhooks et le fournisseur d’identité que vous configurez. Elle lit aussi le [catalogue de modèles](/fr/guide/gateway/providers#models) public sur `https://models.dev`, sauf si vous définissez `MODELS_DEV_URL`.

## Exécuter la passerelle en tant que service

Cet exemple présente une unité systemd. Créez un utilisateur système `delino-gateway` et enregistrez les paramètres dans le fichier `/etc/delino-gateway/env` avec les permissions `0600`, à raison d’une ligne `NAME=value` par paramètre. Placez les valeurs JSON entre guillemets simples.

```ini
[Unit]
Description=Delino Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=delino-gateway
EnvironmentFile=/etc/delino-gateway/env
ExecStart=/usr/local/bin/delino-gateway serve
Restart=on-failure
TimeoutStopSec=45

[Install]
WantedBy=multi-user.target
```

Avec des conteneurs, fournissez les paramètres à l’aide de la fonctionnalité de gestion des secrets de votre plateforme. Le conteneur n’a besoin d’aucun volume.

## Arrêter la passerelle {#stop}

À la réception de SIGTERM ou de SIGINT, la passerelle refuse les nouvelles connexions et laisse 15 secondes aux requêtes en cours pour se terminer. Une requête qui n’a pas encore atteint un fournisseur reçoit le code d’état 503.

Au bout de 15 secondes, la passerelle annule les requêtes restantes, les enregistre avec l’état `uncertain` et se termine avec le code de sortie 1. [Régularisez ces requêtes](/fr/guide/gateway/usage#settle). Si toutes les requêtes se sont terminées à temps, le code de sortie est 0.

Accordez au processus au moins 35 secondes avant que votre gestionnaire de services ne force son arrêt :

- systemd : `TimeoutStopSec=45`.
- Docker : `docker stop -t 35 <container>`. Le délai par défaut de 10 secondes est trop court.
- Kubernetes : `terminationGracePeriodSeconds: 45`.

## Exécuter plusieurs processus {#replicas}

Vous pouvez exécuter plusieurs processus de passerelle avec la même base de données. Tous les processus partagent les budgets, les limites de débit pour l’inférence, les sessions et la file d’attente. Dans les versions ultérieures à la 0.7.4, chaque processus compte les tentatives liées aux mots de passe séparément et remet ses compteurs à zéro au redémarrage. Pour chaque adresse e-mail ou jeton et chaque adresse IP du client, il autorise au total jusqu’à dix tentatives, en comptant les échecs des 15 dernières minutes et les tentatives en cours. Lorsque la passerelle refuse une tentative, elle renvoie HTTP 429 avec l’en-tête `Retry-After`.

- Utilisez la même version, les mêmes valeurs pour `DATABASE_URL` et `MASTER_KEY` et les mêmes paramètres pour chaque processus. Les coffres de secrets et les webhooks sont configurés par processus : une différence entraîne donc des erreurs sur certaines requêtes seulement.
- Le répartiteur de charge n’a pas besoin d’affinité de session.
- Collectez les métriques de chaque processus via `/metrics`.

L’ajout de processus améliore la disponibilité. Il n’augmente pas le nombre d’opérations d’écriture par seconde, car tous les processus écrivent dans la même ligne de la base de données. Chaque requête d’inférence entraîne plusieurs opérations d’écriture, et la durée de chacune augmente avec le nombre de requêtes, d’enregistrements d’utilisation et d’entrées d’audit conservés. Si la passerelle ralentit, réduisez les valeurs de [`REQUEST_TTL`, `USAGE_TTL` et `AUDIT_TTL`](/fr/guide/gateway/settings) et effectuez des tests sous une charge réaliste.

## Vérifier l’état de santé du processus {#health}

| Point de terminaison | Succès | Utilisation                                                                                                                                                                                         |
| -------------------- | ------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /livez`         | 204    | Le processus est en cours d’exécution. Utilisez ce point de terminaison pour décider s’il faut le redémarrer.                                                                                       |
| `GET /readyz`        | 204    | La passerelle peut lire sa base de données et, avec Hybrid, dispose d’une politique valide. Utilisez ce point de terminaison pour le répartiteur de charge. En cas d’échec, le code d’état est 503. |

L’état des fournisseurs n’a aucune incidence sur ces résultats. La page [Requêtes et surveillance](/fr/guide/gateway/monitoring) décrit les métriques, les traces et les alertes.

## Liste de contrôle pour la mise en production

1. `MASTER_KEY` est dans un gestionnaire de secrets, à l’écart des sauvegardes de la base de données.
2. La base de données est sauvegardée quotidiennement et vous avez testé une [restauration](/fr/guide/gateway/backup-upgrade#disaster).
3. TLS est activé et `/metrics` n’est pas accessible au public.
4. L’espace de travail dispose d’un [budget](/fr/guide/gateway/policies#budgets) et chaque clé virtuelle est soumise à des limites.
5. Les [sondes de santé](/fr/guide/gateway/routing#health) sont activées pour les fournisseurs qui ont une liste de modèles. Dans la version 0.7.1 et les versions antérieures, vous avez aussi défini `Failures` pour les autres fournisseurs.
6. Les [alertes](/fr/guide/gateway/monitoring#alerts) relatives aux budgets et aux incidents parviennent à votre équipe.
7. Les applications ne font pas de [nouvelles tentatives](/fr/guide/gateway/applications#retries) automatiques pour les requêtes dont l’issue est incertaine.

## Supprimer la passerelle {#removal}

1. Configurez vos applications pour utiliser un autre point de terminaison et révoquez les clés virtuelles.
2. Révoquez les clés de fournisseur auprès de chaque fournisseur.
3. Arrêtez la passerelle et supprimez le fichier exécutable ou l’image du conteneur.
4. Supprimez la base de données et ses sauvegardes si vous n’avez plus besoin des enregistrements d’utilisation et d’audit. Supprimez ensuite la clé d’installation.

## Étapes suivantes

- [Sauvegarde et mise à niveau](/fr/guide/gateway/backup-upgrade)
- [Référence des paramètres](/fr/guide/gateway/settings)
