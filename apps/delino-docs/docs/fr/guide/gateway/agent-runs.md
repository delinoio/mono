# Exécutions d’agents

Une exécution regroupe les requêtes qu’un agent envoie lorsqu’il s’exécute une fois. Vous pouvez définir des limites pour une exécution, afficher ses requêtes et ses appels d’outils dans une seule trace et l’arrêter en même temps que ses exécutions enfants.

La passerelle ne démarre ni n’arrête le processus de l’agent. Elle contrôle uniquement les requêtes adressées aux modèles dans le cadre de l’exécution.

## Démarrer une exécution

Dans la console, ouvrez **Exécutions d’agents** et sélectionnez **+ Démarrer une exécution**. Avec la CLI :

```bash
run="$(printf '%s\n' '{"KeyID":"<virtual-key-id>","Requests":200,"MicroUSD":5000000}' |
  delino-gateway rpc run.start --input - --json)"
run_id="$(printf '%s\n' "$run" | jq -er '.ID')"
```

| Champ                            | Signification                                                                                                                 |
| -------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `KeyID`                          | Clé virtuelle de l’exécution. Vous devez être propriétaire de la clé ou disposer de l’autorisation `manage`.                  |
| `ParentID`                       | Exécution à l’origine de cette exécution. L’utilisation est également comptabilisée dans les limites des exécutions parentes. |
| `Runtime`                        | Nom d’un [webhook](/fr/guide/gateway/settings#webhooks) enregistré qui reçoit une notification d’arrêt.                       |
| `Requests`, `Tokens`, `MicroUSD` | Limites de l’exécution. Une valeur nulle ou un champ omis indique l’absence de limite.                                        |

Vous devez disposer de l’autorisation `use`.

## Envoyer des requêtes dans le cadre de l’exécution

Indiquez l’ID de l’exécution dans l’en-tête `X-Delino-Gateway-Run` de chaque requête :

```bash
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $virtual_key" \
  -H "X-Delino-Gateway-Run: $run_id" \
  -H 'Content-Type: application/json' \
  -d '{"model":"coding","messages":[{"role":"user","content":"Hello"}]}'
```

Une requête sans cet en-tête ne fait pas partie de l’exécution. Pour qu’un agent ne puisse travailler que dans le cadre de son exécution, donnez-lui une [clé éphémère](/fr/guide/gateway/virtual-keys#ephemeral) avec le champ `RunID` :

```bash
printf '%s\n' "{\"KeyID\":\"<virtual-key-id>\",\"RunID\":\"$run_id\",\"ExpiresAt\":\"2027-01-15T04:00:00Z\"}" |
  delino-gateway rpc key.derive --input - --json
```

Cette clé fonctionne uniquement avec l’en-tête de son exécution. Sans cet en-tête, la requête reçoit le code d’état 401.

## Enregistrer les appels d’outils

La passerelle voit les appels d’outils proposés par un modèle, mais ne sait pas s’ils sont réellement exécutés. Le programme qui exécute les outils peut signaler le résultat de chaque appel :

```bash
printf '%s\n' '{
  "RunID": "<run-id>",
  "RequestID": "<request-id>",
  "CallID": "call-1",
  "Name": "read_file",
  "DurationMS": 12,
  "Outcome": "success"
}' | delino-gateway rpc tool.record --input -
```

- `RequestID` correspond à l’en-tête `X-Request-ID` d’une requête de l’exécution.
- `Outcome` peut prendre la valeur `success`, `failed` ou `blocked`. Pour `blocked`, envoyez également la règle `Rule` qui a bloqué l’appel.
- Vous ne pouvez signaler un ID d’appel qu’une seule fois par requête.
- N’envoyez ni les arguments ni les résultats. La passerelle ne dispose d’aucun champ pour ces données.

## Consulter la trace

Sélectionnez une exécution dans **Exécutions d’agents**. La trace affiche l’arborescence des exécutions, la chronologie des requêtes, des tentatives et des basculements, ainsi que les appels d’outils signalés. Avec la CLI, utilisez `run.list`, puis `run.get` avec le champ `RunID`. Le résultat contient également l’utilisation de l’exécution et de ses exécutions enfants.

## Arrêter une exécution {#stop}

1. Dans la trace, sélectionnez **Arrêter l’exécution**. Avec la CLI, vous devez disposer de l’autorisation `manage` :

   ```bash
   printf '%s\n' '{"RunID":"<run-id>"}' | delino-gateway rpc run.stop --input -
   ```

2. La passerelle arrête l’exécution et toutes ses exécutions enfants. Elle refuse les nouvelles requêtes avec le code d’état 401, supprime les requêtes en attente, annule les requêtes actives et révoque les clés éphémères des exécutions. Elle envoie une notification `run.stop` à chaque environnement d’exécution enregistré.
3. Assurez-vous que le processus de l’agent est terminé. La passerelle ne peut pas le vérifier.
4. Sélectionnez **Confirmer l’arrêt** ou utilisez `run.confirm`. L’exécution affiche alors **Arrêt confirmé**.

Vous ne pouvez pas redémarrer une exécution arrêtée. Si une exécution figure dans le champ `NotificationFailures` du résultat, son webhook n’est pas enregistré et vous devez arrêter vous-même l’environnement d’exécution. Une requête annulée peut tout de même entraîner des frais. Consultez [Régulariser une requête au coût incertain](/fr/guide/gateway/usage#settle).

## Étapes suivantes

- [Utilisation et coûts](/fr/guide/gateway/usage) explique comment regrouper les coûts par exécution.
- [Requêtes et surveillance](/fr/guide/gateway/monitoring) décrit les webhooks.
- [Exploiter avec un agent d’IA](/fr/guide/gateway/ai-agents) explique comment laisser un agent gérer la passerelle elle-même.
