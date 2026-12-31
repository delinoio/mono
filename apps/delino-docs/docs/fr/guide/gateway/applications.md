# Connecter une application

Une application a besoin de trois valeurs : l’adresse de la passerelle, une clé virtuelle et le nom d’un alias. La plupart des SDK ne nécessitent aucune autre modification.

## Valeurs pour chaque SDK {#values}

| SDK                       | URL de base                      | Clé                           | Modèle         |
| ------------------------- | -------------------------------- | ----------------------------- | -------------- |
| OpenAI et SDK compatibles | `https://gateway.example.org/v1` | Clé virtuelle comme clé d’API | Nom de l’alias |
| Anthropic                 | `https://gateway.example.org`    | Clé virtuelle comme clé d’API | Nom de l’alias |
| Google Gen AI             | `https://gateway.example.org`    | Clé virtuelle comme clé d’API | Nom de l’alias |

La requête doit utiliser le format natif du fournisseur associé à l’alias. La passerelle ne convertit pas les formats. Pour le SDK Anthropic, utilisez un alias dont les routes mènent à un fournisseur qui autorise `/v1/messages`. Pour le SDK Google, utilisez un alias dont les routes mènent à un fournisseur qui autorise les opérations Gemini.

Conservez la clé virtuelle dans votre gestionnaire de secrets et transmettez-la sous forme de variable d’environnement. Ne l’intégrez pas au code d’une application web exécutée dans le navigateur ou d’une application mobile.

## SDK OpenAI

Python :

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url="https://gateway.example.org/v1",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)
```

TypeScript :

```ts
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: "https://gateway.example.org/v1",
  apiKey: process.env.GATEWAY_KEY,
  maxRetries: 0,
});
const response = await client.chat.completions.create({
  model: "coding",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

Les SDK OpenAI lisent également les variables d’environnement `OPENAI_BASE_URL` et `OPENAI_API_KEY`. La console affiche ces valeurs sur la page **Vue d’ensemble**.

## SDK Anthropic

```python
import os

import anthropic

client = anthropic.Anthropic(
    base_url="https://gateway.example.org",
    api_key=os.environ["GATEWAY_KEY"],
    max_retries=0,
)
message = client.messages.create(
    model="writer",
    max_tokens=256,
    messages=[{"role": "user", "content": "Hello"}],
)
print(message.content[0].text)
```

Les méthodes de `client.beta` fonctionnent pour les messages et pour le comptage des jetons. La passerelle transmet leur paramètre de requête `beta=true` ainsi que les en-têtes `Anthropic-Version` et `Anthropic-Beta`. La version 0.3.0 et les versions antérieures refusent `beta=true` avec le statut 400.

## SDK Google Gen AI

```python
import os

from google import genai

client = genai.Client(
    api_key=os.environ["GATEWAY_KEY"],
    http_options={"base_url": "https://gateway.example.org"},
)
response = client.models.generate_content(model="gemini", contents="Hello")
print(response.text)
```

## Connecter un agent de programmation {#coding-agents}

`delino-gateway setup` configure Claude Code, Codex ou OpenCode 2 pour un alias. La commande fonctionne sous Linux et macOS et nécessite une version ultérieure à la 0.3.0. Les versions publiées ne contiennent que des exécutables Linux : sous macOS, [compilez la commande à partir du code source](/fr/guide/gateway/installation#build).

1. Préparez l’alias. Son fournisseur doit autoriser l’opération du client, et ses routes ont besoin des fonctionnalités `streaming`, `tools` et `reasoning` :

   | Client      | Argument      | Opération              | Fichier modifié                     |
   | ----------- | ------------- | ---------------------- | ----------------------------------- |
   | Claude Code | `claude-code` | `/v1/messages`         | `~/.claude/settings.json`           |
   | Codex       | `codex`       | `/v1/responses`        | `~/.codex/config.toml`              |
   | OpenCode 2  | `opencode`    | `/v1/chat/completions` | `~/.config/opencode/opencode.jsonc` |

2. [Enregistrez une connexion](/fr/guide/gateway/cli#saved-login). Examinez ensuite les modifications et appliquez-les :

   ```bash
   delino-gateway setup claude-code --model coding --issue-key --dry-run
   delino-gateway setup claude-code --model coding --issue-key
   ```

3. Redémarrez les sessions du client en cours d’exécution.

La commande ne modifie que les paramètres de votre utilisateur et conserve vos autres paramètres ainsi qu’une sauvegarde. `--issue-key` crée une clé virtuelle portant le nom du client et de l’ordinateur, et l’écrit dans un fichier privé que vous seul pouvez lire. Pour utiliser une clé que vous possédez déjà, définissez `DELINO_GATEWAY_KEY` ou transmettez la clé à la commande par un tube.

| Option               | Signification                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--model <alias>`    | Alias pour toutes les tâches du client, y compris en arrière-plan.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `--context <tokens>` | Taille du contexte de l’alias. Sans cette option, le client utilise sa propre valeur pour un modèle inconnu. Claude Code utilise un million de jetons.                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `--issue-key`        | Crée une clé virtuelle avec votre connexion. Si vous répétez la commande, elle conserve la clé déjà créée. Dans les versions ultérieures à la 0.7.4, elle refuse de réutiliser la clé pour un autre espace de travail : exécutez `--undo`, révoquez l’ancienne clé, puis refaites la configuration. À partir de la version 0.9.0, elle refuse aussi de réutiliser une clé sans espace de travail enregistré, par exemple une clé créée par la version 0.7.4 ou une version antérieure. Suivez les mêmes étapes. Cette option nécessite les autorisations `manage` et `use`. |
| `--cloud`            | Utilise [Gateway Cloud](/fr/guide/gateway/cloud) et sa connexion.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `--url <url>`        | Adresse de la passerelle. Avec `--issue-key`, la valeur par défaut est le serveur de votre connexion enregistrée.                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `--dry-run`          | Affiche les modifications sans écrire de fichier ni émettre de clé.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `--undo`             | Rétablit les paramètres précédents. Un paramètre que vous avez modifié ensuite est conservé.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |

Pour annuler les modifications :

```bash
delino-gateway setup claude-code --undo
```

- La clé virtuelle fonctionne encore après `--undo`. La commande affiche son identifiant afin que vous puissiez [la révoquer](/fr/guide/gateway/virtual-keys).
- Les réponses longues nécessitent une [limite de temps](/fr/guide/gateway/inference-api#limits) plus élevée. Définissez `TimeoutSeconds` dans l’espace de travail et dans chaque route, par exemple sur `1800`.
- Claude Code utilise la réflexion adaptative (adaptive thinking). Sélectionnez un modèle qui la prend en charge.
- N’activez pas la découverte de modèles d’un client, car `GET /v1/models` ne répertorie pas les alias. Codex demande cette liste de lui-même et continue lorsque la passerelle refuse la requête.
- La commande ne modifie pas un répertoire de configuration situé dans un dépôt Git. Si une variable de votre terminal est prioritaire sur les paramètres, par exemple `ANTHROPIC_AUTH_TOKEN`, la sortie en indique le nom.

Pour que l’agent gère aussi la passerelle, consultez [Exploiter avec un agent d’IA](/fr/guide/gateway/ai-agents).

## Streaming

Utilisez la fonctionnalité de streaming du SDK. Deux conditions s’appliquent :

- Le fournisseur doit autoriser l’opération.
- La route doit disposer de la [fonctionnalité](/fr/guide/gateway/routing#route-fields) `streaming`. Dans le cas contraire, la requête reçoit le statut 422 avec le code `no_eligible_route`.

La même règle s’applique à `tools`, `structured_outputs`, `images` et `reasoning`.

Si la connexion est interrompue pendant un flux, la passerelle ne le reprend pas et n’envoie pas la requête à un autre fournisseur.

## Nouvelles tentatives {#retries}

De nombreux SDK renvoient les requêtes qui ont échoué. La passerelle essaie déjà les autres routes, donc des tentatives supplémentaires peuvent multiplier la charge et les coûts. Désactivez les nouvelles tentatives automatiques du SDK, comme dans les exemples, et appuyez-vous sur la réponse pour décider :

- Lisez l’en-tête `X-Delino-Gateway-Retryable`. Si sa valeur est `true`, vous pouvez renvoyer la requête. Si la réponse contient un en-tête `Retry-After`, attendez le délai indiqué.
- Si la valeur est `false`, ne renvoyez pas la requête. Le code `uncertain` indique que le fournisseur a peut-être déjà exécuté la tâche.

Si vous devez vous assurer qu’une requête n’est exécutée qu’une seule fois, envoyez un en-tête [`Idempotency-Key`](/fr/guide/gateway/inference-api#idempotency).

## Conserver l’identifiant de la requête

Chaque réponse contient un en-tête `X-Request-ID`. Consignez-le dans le journal de votre application. Il permet d’identifier la requête dans la section **Requêtes** de la console et dans `request.get`.

```python
raw = client.chat.completions.with_raw_response.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
)
print(raw.headers["x-request-id"], raw.parse().choices[0].message.content)
```

## Ajouter des étiquettes de coût {#labels}

Envoyez un objet JSON dont les valeurs sont des chaînes de caractères dans l’en-tête `X-Delino-Gateway-Tags`. Vous pourrez ensuite [regrouper les coûts](/fr/guide/gateway/usage#group) par étiquette.

```python
response = client.chat.completions.create(
    model="coding",
    messages=[{"role": "user", "content": "Hello"}],
    extra_headers={"X-Delino-Gateway-Tags": '{"project":"search","env":"production"}'},
)
```

La passerelle enregistre les étiquettes avec les données d’utilisation. N’y incluez pas de données personnelles ni de secrets.

## Comparer des modèles dans le Playground {#playground}

Le Playground envoie une même entrée à 16 alias au maximum et affiche les réponses, la latence, le nombre de jetons et le coût.

1. Ouvrez la section **Requêtes**, puis l’onglet **Playground**.
2. Collez le jeton d’une clé virtuelle. Saisissez les alias et le texte d’entrée.
3. Sélectionnez **J’autorise ces appels et leurs frais**, puis **Comparer les modèles**.

**Avertissement :** le Playground envoie des requêtes réelles. Le fournisseur les facture.

## Étapes suivantes

- [API d’inférence](/fr/guide/gateway/inference-api) répertorie les opérations, les en-têtes et les codes d’erreur.
- [Dépannage](/fr/guide/gateway/troubleshooting) vous aide en cas de requêtes refusées.
