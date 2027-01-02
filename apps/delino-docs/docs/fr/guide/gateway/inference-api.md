# API d’inférence

La passerelle accepte les API HTTP natives des fournisseurs à sa propre adresse. Cette page répertorie les opérations, les en-têtes, les codes d’état et les limites.

## Authentification

Envoyez une seule clé virtuelle, à l’un des emplacements suivants :

- `Authorization: Bearer <virtual-key>`
- `X-Api-Key: <virtual-key>`, pour les clients Anthropic
- `X-Goog-Api-Key: <virtual-key>`, pour les clients Gemini

Une requête contenant deux identifiants différents reçoit le code d’état 401. Dans les versions ultérieures à la 0.3.0, la même clé peut figurer dans deux en-têtes. La passerelle accepte également le paramètre de requête `key` des clients Gemini. Ne l’utilisez pas, car les proxys peuvent enregistrer les URL dans leurs journaux. La passerelle le supprime avant de transmettre la requête au fournisseur.

## Opérations {#operations}

Un fournisseur doit autoriser une opération dans son paramètre `Operations`. Utilisez les chemins du tableau suivant. Par défaut, un fournisseur réel n’autorise que `/v1/chat/completions`.

| Groupe            | Méthode et chemin                                                                                                             |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Texte OpenAI      | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/responses/input_tokens`, `POST /v1/embeddings`                   |
| Réponses stockées | `GET /v1/responses/{id}`, `GET /v1/responses/{id}/input_items`, `DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` |
| Modèles           | `GET /v1/models`, `GET /v1/models/{id}`                                                                                       |
| Anthropic         | `POST /v1/messages`, `POST /v1/messages/count_tokens`                                                                         |
| Gemini            | `POST /v1/models/{model}:<method>` et `POST /v1beta/models/{model}:<method>`                                                  |
| Images            | `POST /v1/images/generations`, `POST /v1/images/edits`                                                                        |
| Audio             | `POST /v1/audio/speech`, `POST /v1/audio/transcriptions`                                                                      |
| Realtime          | WebSocket sur `GET /v1/realtime?model=<alias>`                                                                                |
| Fichiers          | `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `GET /v1/files/{id}/content`, `DELETE /v1/files/{id}`                |
| Lots              | `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`                                 |
| Vidéo OpenRouter  | `POST /api/v1/videos`, `GET /api/v1/videos/models`, `GET /api/v1/videos/{id}`, `GET /api/v1/videos/{id}/content`              |
| Autres            | `POST /v1/rerank`, `POST /v1/moderations`, `POST /v1/ocr`, `POST /v1/search`                                                  |

Les méthodes Gemini sont `generateContent`, `streamGenerateContent`, `countTokens`, `embedContent`, `batchEmbedContents` et `predict`.

La passerelle transmet la requête dans son format natif. Consultez la documentation du fournisseur pour vérifier qu’il prend en charge l’opération. La passerelle connaît les champs de premier niveau de chaque format. Elle refuse les champs inconnus, les paramètres de requête inconnus et les champs en double avec le code d’état 400. Une fonctionnalité très récente du fournisseur peut donc ne pas fonctionner. Pour les opérations Anthropic, elle accepte le paramètre de requête `beta=true`. Pour les opérations Gemini, elle accepte uniquement `json`, `json;enum-encoding=int` et `sse` pour les paramètres de requête `alt` et `$alt`, et refuse `proto`, `media` et les autres valeurs avec le code HTTP 400 `invalid_request`.

## Niveaux de service {#service-tiers}

Vous pouvez omettre `service_tier` ou lui attribuer la valeur `null` sur `/v1/chat/completions`, `/v1/responses` et `/v1/messages`. Chat Completions et Responses acceptent aussi `auto`, `default`, `flex` et `on_demand`. Messages accepte aussi `auto` et `standard_only`. La passerelle transmet les valeurs acceptées sans les modifier.

La passerelle ne peut pas appliquer un tarif distinct à un niveau de service. Pour toute autre valeur, comme `fast` ou `priority`, la passerelle renvoie l’erreur HTTP 400 `invalid_request` avant que la requête atteigne le fournisseur. Désactivez le mode rapide si votre client envoie l’une de ces valeurs. Si vous laissez le fournisseur choisir le niveau de service, vérifiez que le niveau par défaut du compte fournisseur correspond aux tarifs de la route.

## Sélectionner le modèle {#model}

- Envoyez l’alias dans le champ `model`. Pour Gemini, l’alias figure dans l’URL : `/v1beta/models/<alias>:generateContent`.
- Si un `DefaultAlias` est défini dans l’espace de travail, les chemins suivants fonctionnent sans modèle : `/v1/chat/completions`, `/v1/responses`, `/v1/embeddings`, `/v1/messages` et `/v1/audio/speech`. Sans alias par défaut, la requête reçoit le code d’état 400.
- Les opérations qui ne précisent pas de modèle, comme `GET /v1/models` ou celles sur les fichiers et les lots, utilisent les routes de l’alias par défaut. Définissez un `DefaultAlias` dans la [configuration de l’espace de travail](/fr/guide/gateway/configuration#settings) avant de les utiliser.
- `GET /v1/models` renvoie la liste des modèles du fournisseur associé à l’alias par défaut. Cette liste ne contient pas les alias.

Si le corps d’une requête Gemini répète le modèle, celui-ci doit prendre la forme `models/<alias>`. La passerelle n’autorise ce champ que dans `embedContent`, dans les éléments de `batchEmbedContents` et dans le champ `generateContentRequest` de `countTokens`.

## En-têtes de requête {#request-headers}

| En-tête                     | Signification                                                                                                                          |
| --------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `Idempotency-Key`           | Exécute une requête logique une seule fois. Voir [Idempotence](#idempotency).                                                          |
| `X-Delino-Gateway-Session`  | ID de session. La passerelle privilégie la dernière clé de fournisseur utilisée pour la [session](/fr/guide/gateway/routing#sessions). |
| `X-Delino-Gateway-Task`     | Nom de la tâche pour les [règles de routage](/fr/guide/gateway/routing#rules).                                                         |
| `X-Delino-Gateway-Tags`     | Objet JSON contenant des étiquettes textuelles pour le suivi de l’utilisation, limité à 4096 octets.                                   |
| `X-Delino-Gateway-Customer` | ID du client. La politique de la clé doit inclure [`TrustedCustomer`](/fr/guide/gateway/policies#customers).                           |
| `X-Delino-Gateway-Priority` | Classe de priorité pour la [file d’attente](/fr/guide/gateway/policies#queue).                                                         |
| `X-Delino-Gateway-Run`      | [ID d’exécution](/fr/guide/gateway/agent-runs).                                                                                        |

La passerelle n’envoie au fournisseur que les en-têtes `Accept`, `Range`, `Content-Type`, `Anthropic-Version`, `Anthropic-Beta` et `OpenAI-Beta`, ainsi que son propre identifiant. Elle supprime les cookies et tous les autres en-têtes. Deux [champs du fournisseur](/fr/guide/gateway/providers#fields) font exception : `SessionHeader` envoie un pseudonyme de la session et `ForwardUserAgent` envoie le `User-Agent` du client.

## En-têtes de réponse

| En-tête                      | Signification                                                                                                             |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `X-Request-ID`               | ID de la requête dans la passerelle.                                                                                      |
| `X-Delino-Gateway-Code`      | Code d’erreur. Présent uniquement en cas d’erreur de la passerelle.                                                       |
| `X-Delino-Gateway-Retryable` | `true` si la même requête peut aboutir ultérieurement sans risque d’effectuer le travail deux fois.                       |
| `X-Delino-Gateway-Cache`     | `hit` si la réponse provient du cache des résultats.                                                                      |
| `Retry-After`                | Nombre de secondes avant que la première route soit de nouveau disponible, ou délai d’attente indiqué par le fournisseur. |

Les autres en-têtes du fournisseur ne sont pas transmis.

## Erreurs {#errors}

Le corps d’une réponse d’erreur respecte le format de l’API que vous avez appelée. Pour les chemins OpenAI, `error.code` contient le code de la passerelle. Pour les autres formats, consultez `X-Delino-Gateway-Code`. La passerelle ne transmet pas le texte de l’erreur du fournisseur, car il peut contenir des parties de la requête.

```json
{
  "error": {
    "code": "no_eligible_route",
    "message": "Unprocessable Entity",
    "param": null,
    "type": "no_eligible_route"
  }
}
```

| État                | Code                          | Nouvelle tentative possible | Cause                                                                                                                                                                                                                                                                   |
| ------------------- | ----------------------------- | --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 400                 | `invalid_request`             | Non                         | Chemin, champ ou paramètre de requête inconnu, JSON invalide, ou absence de modèle et d’alias par défaut.                                                                                                                                                               |
| 401                 | `authentication`              | Non                         | Clé virtuelle manquante, inconnue, expirée ou révoquée, ou exécution incorrecte ou arrêtée. Sur Gateway Cloud, l’échec de l’authentification par clé renvoie 401 `invalid_api_key` (et 503 `unavailable` si la consultation de l’annuaire ou de la facturation échoue). |
| 402                 | `budget_exhausted`            | Non                         | Un budget est épuisé ou un plafond de requêtes ou de jetons est atteint.                                                                                                                                                                                                |
| 403                 | `permission_denied`           | Non                         | Une règle de contenu ou d’utilisation des outils a bloqué la requête, le propriétaire de la clé a perdu l’accès ou l’en-tête n’est pas autorisé.                                                                                                                        |
| 403                 | `policy_denied`               | Non                         | Une règle de contenu ou d’utilisation des outils a bloqué la réponse.                                                                                                                                                                                                   |
| 404                 | `resource_unavailable`        | Non                         | Le fichier, le lot, la vidéo ou la réponse est inconnu, a expiré ou appartient à une autre clé.                                                                                                                                                                         |
| 409                 | `idempotency_conflict`        | Non                         | La valeur de `Idempotency-Key` a été utilisée pour une autre requête.                                                                                                                                                                                                   |
| 409                 | `unavailable`, `uncertain`    | Non                         | Une requête avec cette valeur de `Idempotency-Key` s’est terminée et son résultat n’est pas disponible.                                                                                                                                                                 |
| 413                 | `payload_too_large`           | Non                         | Le corps de la requête dépasse 64 Mio.                                                                                                                                                                                                                                  |
| 422                 | `no_eligible_route`           | Non                         | Aucune route ne peut traiter la requête. [Simulez-la](/fr/guide/gateway/routing#simulate) pour en connaître la raison.                                                                                                                                                  |
| 429                 | `rate_limit`                  | Oui                         | Une limite de requêtes ou de jetons par minute de la passerelle ou du fournisseur a été atteinte, ou toutes les routes attendent à cause d’une limite ou d’un [modèle défaillant](/fr/guide/gateway/routing#health).                                                    |
| 429                 | `capacity`                    | Oui                         | Tous les créneaux d’exécution simultanée sont occupés.                                                                                                                                                                                                                  |
| 429                 | `queue_full`, `queue_expired` | Oui                         | La file d’attente est pleine ou la requête a attendu trop longtemps.                                                                                                                                                                                                    |
| 499                 | `cancelled`                   | Non                         | Quelqu’un a arrêté l’exécution ou le client s’est déconnecté.                                                                                                                                                                                                           |
| 502                 | `uncertain`                   | Non                         | La connexion au fournisseur a été interrompue. Le fournisseur a peut-être effectué le travail.                                                                                                                                                                          |
| 503                 | `price_unknown`               | Non                         | Aucun tarif n’est défini pour la route.                                                                                                                                                                                                                                 |
| 503                 | `dispatch_unavailable`        | Variable                    | La configuration a changé pendant la requête ou la clé du fournisseur n’a pas pu être lue.                                                                                                                                                                              |
| 503                 | `settlement_pending`          | Non                         | Le fournisseur a répondu, mais la passerelle n’a pas pu enregistrer le coût.                                                                                                                                                                                            |
| 503                 | `verification_failed`         | Oui                         | La passerelle ne peut pas utiliser sa base de données ou est en cours d’arrêt.                                                                                                                                                                                          |
| 504                 | `timeout`                     | Variable                    | Un délai a expiré. Une nouvelle tentative n’est possible que si la requête n’est pas parvenue au fournisseur.                                                                                                                                                           |
| État du fournisseur | `credential_exhausted`        | Variable                    | Le compte chez le fournisseur n’a plus de crédit, de quota ou d’abonnement.                                                                                                                                                                                             |
| État du fournisseur | `upstream_failure`            | Variable                    | Le fournisseur a refusé la requête, ou la passerelle n’a pas pu s’y connecter. Une nouvelle tentative est possible pour les codes d’état de 500 à 599.                                                                                                                  |

Une fois le flux démarré, la passerelle ne peut plus modifier le code d’état. Si le fournisseur rencontre alors une erreur, le flux se termine sans son événement final habituel.

## Idempotence {#idempotency}

Envoyez une valeur `Idempotency-Key` unique pour chaque requête logique. La passerelle n’envoie alors la requête à un fournisseur qu’une seule fois.

| Deuxième requête avec la même clé              | Réponse                                                                                                      |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| La première requête est en cours               | 202 avec `{"status":"pending","request_id":"<id>"}`                                                          |
| La première requête est terminée               | 409 `unavailable`. Avec le [cache des résultats](/fr/guide/gateway/configuration#cache), la réponse stockée. |
| La première requête a créé un lot ou une vidéo | L’ID du lot ou de la vidéo.                                                                                  |
| L’issue de la première requête est incertaine  | 409 `uncertain`                                                                                              |
| La requête est différente                      | 409 `idempotency_conflict`                                                                                   |

Sauf en cas de conflit, l’en-tête `X-Request-ID` de la deuxième réponse contient l’ID de la première requête. La passerelle conserve la clé pendant 24 heures après la fin de la requête. Si l’issue est incertaine, la clé est conservée jusqu’à ce que vous [régularisiez la requête](/fr/guide/gateway/usage#settle). La clé s’applique également aux appels refusés par le fournisseur. Utilisez donc une nouvelle clé pour une nouvelle tentative.

## Fichiers, lots, vidéos et réponses stockées {#resources}

Le fournisseur stocke ces objets. La passerelle remplace les ID du fournisseur par ses propres ID et ne les accepte que si la même clé virtuelle est utilisée.

- Utilisez l’ID renvoyé par la passerelle, y compris dans les champs tels que `previous_response_id` et `input_file_id`.
- Toutes les requêtes ultérieures sont envoyées au même compte fournisseur. Maintenez cette clé de fournisseur et cette route disponibles.
- La passerelle ne peut pas récupérer un objet supprimé par le fournisseur. Le paramètre `ResourceSeconds` de la configuration de l’espace de travail peut raccourcir la durée d’accès.
- Une liste n’affiche que les objets de la clé virtuelle. Une page vide peut tout de même contenir `"has_more": true`. Dans ce cas, poursuivez avec son `last_id`.
- Les requêtes qui désignent un magasin de vecteurs ou un conteneur du fournisseur sont refusées avec le code d’état 404. Un outil `code_interpreter` avec le conteneur `{"type": "auto"}` fonctionne. Le champ `conversation` n’est pas pris en charge et une requête qui le contient reçoit le code d’état 400.
- Dans les versions ultérieures à la 0.6.4, un fichier d’entrée de lot doit avoir l’usage `batch` et toutes ses lignes doivent désigner le même ID de modèle du fournisseur dans `body.model`. Les autres fichiers sont refusés avec le code d’état 400. La clé virtuelle doit être autorisée à utiliser ce modèle et le modèle doit avoir des tarifs par jeton. Téléversez à nouveau les fichiers que vous avez téléversés avec une version antérieure.
- Dans les versions ultérieures à la 0.6.4, la passerelle enregistre l’utilisation d’un lot la première fois que vous le consultez ou le listez par son intermédiaire après la fin du lot. Elle ne vérifie rien en arrière-plan. D’ici là, la requête reste [à régulariser](/fr/guide/gateway/usage#settle) et conserve une réservation pour tout le fichier.
- Dans les versions ultérieures à la 0.7.4, l’envoi d’un fichier d’entrée de lot est également refusé si le corps d’une requête fait référence à un objet stocké par le fournisseur, comme un fichier ou une réponse antérieure. L’erreur indique la ligne d’entrée.
- Dans les versions ultérieures à la 0.7.4, une réponse en arrière-plan (`"background": true`) sur une route payante conserve sa réservation jusqu’à ce que vous la consultiez ou l’annuliez par l’intermédiaire de la passerelle et que le fournisseur communique son utilisation. La passerelle ne la vérifie pas d’elle-même.
- La passerelle ne peut pas annuler une vidéo chez OpenRouter. L’opération `video.cancel` se contente d’enregistrer votre demande et le fournisseur peut toujours vous facturer la vidéo.

## Limites {#limits}

| Élément                                          | Limite                                                                                       |
| ------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| Corps de la requête                              | 64 Mio                                                                                       |
| Corps de la réponse sans streaming               | 64 Mio                                                                                       |
| Un événement envoyé par le serveur               | 8 Mio                                                                                        |
| Un message Realtime                              | 16 Mio                                                                                       |
| Délai de réception de la requête                 | 2 minutes                                                                                    |
| Durée d’une requête, toutes tentatives comprises | 120 secondes. Modifiez-la avec [`TimeoutSeconds`](/fr/guide/gateway/configuration#settings). |
| Corps de requête compressés (`Content-Encoding`) | Non pris en charge                                                                           |

Les flux et les sessions Realtime prennent également fin à l’expiration du délai. Pour les réponses longues des agents, augmentez `TimeoutSeconds` dans l’espace de travail **et** dans chaque route de l’alias. Sur une route sans valeur propre, chaque tentative prend fin après 120 secondes, même si l’espace de travail autorise une durée plus longue.

## Realtime

Ouvrez une connexion WebSocket à `/v1/realtime?model=<alias>`. Les clients web qui utilisent le sous-protocole `openai-insecure-api-key.<virtual-key>` fonctionnent également. La route nécessite la fonctionnalité `streaming` et un fournisseur réel. La passerelle ne transfère pas une session à un autre fournisseur.

## Étapes suivantes

- [Connecter une application](/fr/guide/gateway/applications) présente des exemples d’utilisation des SDK.
- [Dépannage](/fr/guide/gateway/troubleshooting) répertorie les causes et les solutions.
