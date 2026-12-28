# Configuration de l’espace de travail

Tous les fournisseurs, alias et politiques d’un espace de travail sont regroupés dans un seul document de configuration. Vous pouvez l’exporter au format YAML, examiner une modification avant de l’appliquer et revenir à une révision antérieure. Certains paramètres ne sont disponibles que dans ce document.

Le document ne contient aucun secret. Les clés des fournisseurs et les clés virtuelles n’en font pas partie.

## Modifier la configuration dans la console

1. Ouvrez **Configuration**. La carte **YAML déclaratif de l’espace de travail** affiche le document actuel. Sélectionnez **Copier le YAML**, puis modifiez le texte dans votre éditeur.
2. Sélectionnez **Prévisualiser le YAML**, collez le texte et sélectionnez à nouveau **Prévisualiser le YAML**. La passerelle vérifie le document et répertorie les chemins modifiés.
3. Examinez tous les chemins, puis sélectionnez **Appliquer la révision**.

Pour appliquer une révision ou revenir à une révision antérieure, vous devez disposer des autorisations `manage` et `manage_keys`.

**Avertissement :** le YAML remplace l’intégralité de la configuration. Tout fournisseur ou alias absent du texte est supprimé.

## Modifier la configuration avec la CLI

Vous avez besoin de `jq`. Le format JSON est un format YAML valide, vous pouvez donc modifier directement la sortie de `config.get`.

1. Enregistrez la configuration actuelle, puis modifiez le fichier :

   ```bash
   delino-gateway rpc config.get --json | jq . > workspace.yaml
   ```

2. Prévisualisez la modification :

   ```bash
   preview="$(jq -Rs '{YAML: .}' < workspace.yaml |
     delino-gateway rpc config.preview --input - --json)"
   printf '%s\n' "$preview" | jq '.Changes'
   ```

3. Appliquez le même fichier avec la confirmation obtenue lors de la prévisualisation :

   ```bash
   confirmation="$(printf '%s\n' "$preview" | jq -er '.Confirmation')"
   jq -Rs --arg confirm "$confirmation" '{YAML: ., Confirmation: $confirm}' < workspace.yaml |
     delino-gateway rpc config.apply --input -
   ```

Si le fichier ou la configuration active a changé depuis la prévisualisation, la passerelle refuse la confirmation avec le code `failed_precondition`. Effectuez une nouvelle prévisualisation.

## Exemple

Ce document contient un fournisseur simulé, un alias, un budget quotidien de 10 USD et une file d’attente :

```yaml
Providers:
  demo:
    Name: demo
    Mock: true
Aliases:
  coding:
    Name: coding
    Routes:
      - Provider: demo
        Model: demo-v1
        Context: 8192
        Free: true
DefaultAlias: coding
Policy:
  Limits:
    RPM: 60
    Concurrency: 4
    Windows:
      - Period: daily
        Amount: 10000000
        Reset: "00:00"
        TimeZone: UTC
        Action: block
        Thresholds: [80, 100]
Queue:
  Enabled: true
  Depth: 20
  MaxWaitSeconds: 10
```

Les règles suivantes s’appliquent au document :

- Il s’agit d’une seule table de correspondance YAML de 1 Mio maximum, sans ancres, alias, balises personnalisées ni noms en double.
- Le champ `Name` d’un fournisseur ou d’un alias doit être identique à sa clé dans le document.
- Les champs inconnus et les champs dont le nom évoque un secret, tels que `api_key`, sont refusés.
- Vous ne pouvez pas supprimer un fournisseur qui possède une clé de fournisseur ni modifier son `BaseURL`. Révoquez d’abord la clé.

## Paramètres de l’espace de travail {#settings}

| Paramètre                      | Par défaut    | Signification                                                                                                                                                                                  |
| ------------------------------ | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Providers`                    | Aucun         | [Fournisseurs](/fr/guide/gateway/providers#fields) par nom.                                                                                                                                    |
| `Aliases`                      | Aucun         | [Alias](/fr/guide/gateway/routing#route-fields) par nom.                                                                                                                                       |
| `Pools`                        | Aucun         | [Pools de vos propres comptes](/fr/guide/gateway/account-pools#pool) par nom. Vous ne pouvez pas ajouter ni modifier le pool d’une autre personne.                                             |
| `DefaultAlias`                 | Aucun         | Alias pour les requêtes [sans modèle](/fr/guide/gateway/inference-api#model).                                                                                                                  |
| `Policy`                       | Aucune        | [Politique](/fr/guide/gateway/policies) de l’espace de travail.                                                                                                                                |
| `Keys`, `Customers`            | Aucune        | Politiques par identifiant de clé virtuelle et par identifiant de client.                                                                                                                      |
| `Queue`                        | Désactivée    | [File d’attente](/fr/guide/gateway/policies#queue) pour les requêtes dépassant la limite de simultanéité.                                                                                      |
| `Health.Failures`              | 3             | Nombre d’échecs consécutifs à partir duquel un modèle est considéré comme [défaillant](/fr/guide/gateway/routing#health).                                                                      |
| `Health.Recoveries`            | 1             | Nombre de succès consécutifs à partir duquel le modèle est de nouveau considéré comme opérationnel.                                                                                            |
| `Health.ProbeInterval`         | 0 (désactivé) | Intervalle entre les sondes, en nanosecondes.                                                                                                                                                  |
| `Health.KeyCooldown`           | 1 minute      | Durée de base du [blocage d’une clé de fournisseur](/fr/guide/gateway/routing#blocked-keys) et du délai d’attente d’un [modèle défaillant](/fr/guide/gateway/routing#health), en nanosecondes. |
| `TimeoutSeconds`               | 120           | Durée maximale d’une requête, toutes tentatives comprises. Chaque route a également [sa propre limite](/fr/guide/gateway/inference-api#limits).                                                |
| `FirstSeconds`                 | 0 (désactivé) | Délai maximal avant la première sortie d’une tentative.                                                                                                                                        |
| `IdleSeconds`                  | 0 (désactivé) | Délai maximal entre deux sorties d’un flux.                                                                                                                                                    |
| `StoreResults`, `CacheSeconds` | Désactivé     | [Cache des résultats](#cache).                                                                                                                                                                 |
| `ResourceSeconds`              | 0 (désactivé) | Durée maximale d’accès aux [fichiers, lots, vidéos et réponses enregistrées](/fr/guide/gateway/inference-api#resources).                                                                       |
| `ShadowAlias`, `ShadowPercent` | Désactivé     | [Trafic miroir](#shadow).                                                                                                                                                                      |
| `AllowUnknownPrice`            | `false`       | Autorise les routes sans tarif. Les budgets ne peuvent pas comptabiliser ces requêtes tant que vous ne les avez pas [régularisées](/fr/guide/gateway/usage#settle).                            |

La console et la CLI ne proposent aucun autre moyen de définir `DefaultAlias`, `Queue`, `Health`, les limites de temps, le cache et le trafic miroir. Définissez-les dans ce document.

## Historique et retour arrière {#rollback}

`config.apply` et chaque retour arrière ajoutent une révision. Les modifications effectuées à l’aide des formulaires de la console ou d’actions telles que `alias.set` n’ajoutent pas de révision. Si vous avez besoin d’un historique complet, effectuez toutes les modifications à l’aide du document.

Dans la console, ouvrez l’onglet **Révisions et retour arrière**, sélectionnez **Prévisualiser le retour arrière** sur la ligne d’une révision, examinez les modifications, puis sélectionnez **Revenir à une configuration antérieure**. Avec la CLI :

```bash
delino-gateway rpc config.history --json | jq '.[] | {Version, AppliedAt}'
preview="$(printf '%s\n' '{"Version":1}' |
  delino-gateway rpc config.rollback --input - --json)"
printf '%s\n' "$preview" | jq '.Changes'
printf '%s\n' "$preview" | jq '{Version: 1, Confirmation}' |
  delino-gateway rpc config.rollback --input -
```

Un retour arrière ajoute une nouvelle révision avec l’ancien contenu. Il échoue si l’ancien contenu n’est plus compatible, par exemple parce qu’une clé de fournisseur nécessaire a été révoquée.

## Importer depuis LiteLLM {#litellm}

La passerelle peut lire la liste des modèles d’une configuration LiteLLM et proposer des routes. Elle ne modifie rien.

1. Faites une copie du fichier LiteLLM et supprimez-en les secrets.
2. Dans **Configuration**, ouvrez l’onglet **Import et sauvegardes** et sélectionnez **Examiner l’import LiteLLM**. Avec la CLI :

   ```bash
   jq -Rs '{YAML: .}' < config.yaml |
     delino-gateway rpc config.import --input - --json
   ```

3. Examinez `Routes` et `Warnings`. L’importation lit `model_name`, `model`, `api_base`, `custom_llm_provider` et `fallbacks`. Elle signale les autres paramètres sans les convertir.
4. Ajoutez les fournisseurs, leurs clés et les tarifs. Associez ensuite les alias.

## Cache des résultats {#cache}

Le cache peut répondre à une requête identique sans faire appel au fournisseur. Il est désactivé par défaut, car il stocke les réponses. Les données stockées sont chiffrées avec la clé d’installation.

1. Définissez `StoreResults: true` et attribuez une valeur positive à `CacheSeconds` dans la configuration de l’espace de travail.
2. Définissez une `Version` sur chaque route pouvant utiliser le cache.

Une réponse n’est stockée que si toutes les conditions suivantes sont remplies :

- L’opération est `/v1/chat/completions` ou `/v1/embeddings`, sans streaming.
- La requête a abouti et il ne s’agit pas d’une requête miroir.

Pour obtenir une réponse du cache, il faut que le corps de la requête, la clé virtuelle, le client, l’exécution, les étiquettes et la route soient identiques et que la configuration soit inchangée. La réponse comporte l’en-tête `X-Delino-Gateway-Cache: hit`. Elle ne coûte rien, mais compte comme une requête dans les limites.

Chaque modification de la configuration vide le cache. Pour le vider manuellement, sélectionnez **Vider le cache** dans **Politiques** ou utilisez `cache.invalidate`.

## Trafic miroir {#shadow}

Le trafic miroir envoie une copie de certaines requêtes à un second alias pour comparer les modèles à partir d’entrées réelles. L’application ne reçoit que la réponse du premier alias.

```yaml
ShadowAlias: candidate
ShadowPercent: 5
```

**Avertissement :** les requêtes miroir sont de véritables requêtes. Le fournisseur les facture et elles sont comptabilisées dans les limites de la clé virtuelle et de l’espace de travail. Le second fournisseur voit les entrées de vos utilisateurs.

La passerelle copie uniquement les conversations textuelles envoyées à `/v1/chat/completions` sans outils, images, recherche web ni réponses enregistrées. Les deux alias doivent être soit réels, soit simulés.

Pour comparer les résultats, ouvrez **Requêtes**, puis **Comparaison miroir**, ou utilisez `shadow.compare` avec les paramètres temporels facultatifs `From` et `To`. Le résultat indique le nombre de requêtes, le taux de réussite, la durée moyenne, le nombre de jetons et le coût des deux groupes. Il n’évalue pas la qualité des réponses et les réponses aux requêtes miroir ne sont pas stockées.

## Étapes suivantes

- [Sauvegarde et mise à niveau](/fr/guide/gateway/backup-upgrade) explique comment sauvegarder la configuration avec les données d’utilisation.
