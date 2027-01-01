# Clés virtuelles

Une clé virtuelle est le jeton qu’une application utilise pour envoyer des requêtes d’inférence. Elle fonctionne dans un seul espace de travail. Vous pouvez la limiter, la renouveler et la révoquer sans modifier la clé du fournisseur.

Pour émettre, renouveler ou dériver une clé, vous devez disposer des autorisations `manage` et `use` dans l’espace de travail. Pour modifier ou révoquer une clé, l’autorisation `manage` suffit.

## Émettre une clé

Dans la console, ouvrez **Clés virtuelles** et sélectionnez **Émettre une clé virtuelle**. Saisissez un nom et, si vous le souhaitez, des limites, puis sélectionnez **Émettre une clé virtuelle**.

Avec la CLI :

```bash
printf '%s\n' '{
  "Name": "checkout-service",
  "Models": ["<upstream-model>"],
  "MicroUSD": 50000000,
  "ExpiresAt": "2027-06-30T00:00:00Z"
}' | delino-gateway rpc key.issue --input - --json
```

Le résultat contient `KeyID`, `VersionID` et `Token`. La passerelle ne conserve qu’une empreinte du jeton, copiez-le donc dès maintenant. Le jeton commence par `dgv_`.

| Champ       | Libellé dans la console                                                    | Signification                                                                           |
| ----------- | -------------------------------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `Name`      | **Nom**                                                                    | Un nom pour la reconnaître.                                                             |
| `Owner`     | **ID du compte de service**                                                | Utilisateur ou compte de service propriétaire de la clé. Par défaut, vous.              |
| `ExpiresAt` | **Expiration**                                                             | Fin de validité, au format RFC 3339. Par défaut, la clé n’expire pas.                   |
| `Models`    | **Modèles, séparés par des virgules, ou [] pour n'en accorder aucun**      | Modèles autorisés.                                                                      |
| `Providers` | **Fournisseurs, séparés par des virgules, ou [] pour n'en accorder aucun** | Fournisseurs autorisés.                                                                 |
| `Requests`  | **Plafond de requêtes**                                                    | Nombre maximal de requêtes sur toute la durée de vie de la clé.                         |
| `Tokens`    | **Plafond de jetons**                                                      | Nombre maximal de jetons sur toute la durée de vie de la clé.                           |
| `MicroUSD`  | **Budget en micro-USD**                                                    | Coût maximal sur toute la durée de vie de la clé. 1 USD équivaut à 1 000 000 micro-USD. |

- `Models` compare l’ID du modèle chez le fournisseur, et non le nom de l’alias. Une clé dont la liste contient le nom de l’alias ne peut pas utiliser cet alias.
- Si vous omettez `Models` ou `Providers`, la clé n’ajoute aucune restriction. Une liste vide n’autorise rien.
- Un plafond de zéro signifie qu’il n’y a pas de plafond. Les plafonds ne sont jamais réinitialisés. Pour un budget quotidien, hebdomadaire ou mensuel, utilisez une [politique](/fr/guide/gateway/policies#budgets).

Une clé fonctionne uniquement tant que son propriétaire dispose de l’autorisation `use` dans l’espace de travail. Si le propriétaire quitte l’équipe, les requêtes effectuées avec la clé reçoivent le code d’état 403. Pour les applications, utilisez un [compte de service](/fr/guide/gateway/access#service-accounts) comme propriétaire. Le compte de service doit disposer de l’autorisation `use`.

Pour utiliser vos [propres comptes](/fr/guide/gateway/account-pools), émettez et renouvelez la clé vous-même. Si une autre personne a émis, renouvelé ou dérivé la clé pour vous, celle-ci ne peut pas les utiliser.

## Modifier une clé

Sur la ligne de la clé, sélectionnez **Modifier**. Avec la CLI, envoyez `KeyID` et les champs à modifier :

```bash
printf '%s\n' '{"KeyID":"<key-id>","MicroUSD":80000000}' |
  delino-gateway rpc key.update --input -
```

Les champs omis conservent leur valeur. Les nouvelles valeurs s’appliquent dès la requête suivante. Vous ne pouvez pas modifier une clé révoquée, expirée ou éphémère.

Pour définir des limites de débit, des règles d’accès et des règles de contenu propres à une clé, configurez une [politique de clé](/fr/guide/gateway/policies).

## Renouveler une clé {#rotate}

Le renouvellement crée un nouveau jeton pour la même clé. L’ID de la clé, les limites et l’utilisation enregistrée sont conservés.

1. Sur la ligne de la clé, sélectionnez **Renouveler**. Saisissez une durée de chevauchement en secondes, pendant laquelle l’ancien jeton fonctionne également. Avec la CLI :

   ```bash
   printf '%s\n' '{"KeyID":"<key-id>","OverlapSeconds":3600}' |
     delino-gateway rpc key.rotate --input - --json
   ```

2. Copiez le nouveau jeton dans l’application.
3. Dans **Clés virtuelles** ou avec `key.list`, vérifiez que la nouvelle version comporte une date de dernière utilisation dans `LastUsed`.

**Avertissement :** Sans chevauchement, l’ancien jeton cesse immédiatement de fonctionner.

Pour mettre fin au chevauchement avant l’heure prévue, révoquez uniquement l’ancienne version :

```bash
printf '%s\n' '{"KeyID":"<key-id>","VersionID":"<old-version-id>"}' |
  delino-gateway rpc key.revoke --input -
```

### Planifier un renouvellement {#schedule}

La passerelle peut renouveler une clé à une heure donnée et écrire le nouveau jeton dans un coffre de secrets. L’opérateur enregistre la destination dans le [paramètre `SECRET_STORES`](/fr/guide/gateway/settings#secret-stores) en indiquant `delivery` comme finalité.

Dans la console, sélectionnez **Examiner** sur la ligne de la clé, puis **Planifier la rotation**. Avec la CLI :

```bash
printf '%s\n' '{
  "KeyID": "<key-id>",
  "At": "2027-01-15T03:00:00Z",
  "Destination": "<store-ref>",
  "OverlapSeconds": 86400
}' | delino-gateway rpc key.schedule --input -
```

`key.list` indique l’état du renouvellement :

| État          | Signification                                                                                                                         |
| ------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| `scheduled`   | L’heure prévue n’est pas encore arrivée.                                                                                              |
| `unconfirmed` | La passerelle a lancé la transmission, mais n’a pas reçu de confirmation. Le nouveau jeton ne fonctionne pas.                         |
| `delivered`   | Le coffre de secrets a confirmé la réception du nouveau jeton. Celui-ci est actif et le chevauchement avec l’ancien jeton a commencé. |
| `failed`      | La transmission a échoué. L’ancien jeton fonctionne toujours, mais pas le nouveau.                                                    |
| `cancelled`   | Quelqu’un a annulé le renouvellement ou la clé n’était plus active.                                                                   |

La passerelle n’envoie jamais deux fois le même jeton. Après un échec (`failed`), corrigez le problème du coffre et planifiez un nouveau renouvellement. Si l’état reste `unconfirmed`, annulez d’abord le renouvellement avec **Annuler la rotation** ou `key.cancel`. La valeur enregistrée dans le coffre n’est alors plus valide, renouvelez donc la clé et enregistrez le nouveau jeton.

## Révoquer une clé

Sur la ligne de la clé, sélectionnez **Révoquer**. Avec la CLI :

```bash
printf '%s\n' '{"KeyID":"<key-id>"}' | delino-gateway rpc key.revoke --input -
```

Tous les jetons de la clé et toutes ses clés éphémères cessent immédiatement de fonctionner et reçoivent le code d’état 401. La révocation est irréversible. La clé reste dans la liste et ses données d’utilisation restent disponibles.

## Clés éphémères {#ephemeral}

Une clé éphémère est une clé enfant d’une clé virtuelle. Donnez-la à une tâche de courte durée plutôt que la clé parente. Son jeton commence par `dge_`.

Dans la console, sélectionnez **Examiner** sur la ligne de la clé, puis **Émettre une clé éphémère**. Avec la CLI :

```bash
printf '%s\n' '{
  "KeyID": "<parent-key-id>",
  "ExpiresAt": "2027-01-15T04:00:00Z",
  "Requests": 100
}' | delino-gateway rpc key.derive --input - --json
```

- `ExpiresAt` est obligatoire et ne peut pas être postérieur à la date d’expiration de la clé parente.
- La clé enfant ne peut pas autoriser davantage de modèles ou de fournisseurs que sa clé parente.
- L’utilisation de la clé enfant est également comptabilisée dans les limites de la clé parente.
- Avec un `RunID`, la clé ne fonctionne que pour une seule [exécution d’agent](/fr/guide/gateway/agent-runs).
- Vous ne pouvez pas modifier ou renouveler une clé éphémère, ni en dériver une autre clé. Vous pouvez la révoquer.

## Étapes suivantes

- [Connecter une application](/fr/guide/gateway/applications) indique où placer le jeton.
- [Politiques et budgets](/fr/guide/gateway/policies) explique comment ajouter des limites de débit et des budgets.
