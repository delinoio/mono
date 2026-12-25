# Connecter une application

Une application a besoin de trois valeurs : l’adresse de la passerelle, une clé virtuelle et le nom d’un alias. La plupart des SDK ne nécessitent aucune autre modification.

## Valeurs pour chaque SDK {#values}

| SDK                       | URL de base                      | Clé                           | Modèle         |
| ------------------------- | -------------------------------- | ----------------------------- | -------------- |
| OpenAI et SDK compatibles | `https://gateway.example.org/v1` | Clé virtuelle comme clé d’API | Nom de l’alias |
| Anthropic                 | `https://gateway.example.org`    | Clé virtuelle comme clé d’API | Nom de l’alias |
| Google Gen AI             | `https://gateway.example.org`    | Clé virtuelle comme clé d’API | Nom de l’alias |

Le format de la requête doit être le format natif du fournisseur associé à l’alias. La passerelle ne convertit pas les formats. Pour le SDK Anthropic, utilisez un alias dont les routes mènent à un fournisseur qui autorise `/v1/messages`. Pour le SDK Google, utilisez un alias dont les routes mènent à un fournisseur qui autorise les opérations Gemini.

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

Les méthodes de `client.beta` ne fonctionnent pas. Elles ajoutent le paramètre de requête `beta=true`, que la passerelle refuse avec le statut 400. La passerelle transmet les en-têtes `Anthropic-Version` et `Anthropic-Beta`.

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

## Streaming

Utilisez la fonction de streaming du SDK. Deux conditions s’appliquent :

- Le fournisseur doit autoriser l’opération.
- La route doit disposer de la [fonctionnalité](/fr/guide/gateway/routing#route-fields) `streaming`. Dans le cas contraire, la requête reçoit le statut 422 avec le code `no_eligible_route`.

La même règle s’applique à `tools`, `structured_outputs`, `images` et `reasoning`.

Si la connexion est interrompue pendant un flux, la passerelle ne reprend pas le flux et n’envoie pas la requête à un autre fournisseur.

## Nouvelles tentatives {#retries}

De nombreux SDK renvoient les requêtes qui ont échoué. La passerelle essaie déjà les autres routes. Des tentatives supplémentaires peuvent donc multiplier la charge et les coûts. Désactivez les nouvelles tentatives automatiques du SDK, comme dans les exemples, et décidez de la suite en fonction de la réponse :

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
3. Sélectionnez **J’autorise ces appels et les frais associés**, puis **Comparer les modèles**.

**Avertissement :** le Playground envoie des requêtes réelles. Le fournisseur les facture.

## Étapes suivantes

- [API d’inférence](/fr/guide/gateway/inference-api) répertorie les opérations, les en-têtes et les codes d’erreur.
- [Dépannage](/fr/guide/gateway/troubleshooting) vous aide à résoudre les problèmes de requêtes refusées.
