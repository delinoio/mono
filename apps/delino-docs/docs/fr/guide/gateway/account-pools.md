# Pools de vos propres comptes

Un pool réunit derrière un seul alias plusieurs comptes de fournisseur qui vous appartiennent, par exemple deux abonnements. Si un compte atteint une limite, la passerelle continue avec un autre compte du pool.

Les commandes `account` et la page **Comptes** nécessitent la version 0.6.0 ou une version ultérieure. Les actions relatives aux comptes et aux pools nécessitent la version 0.5.0 ou une version ultérieure. Toutes ces fonctionnalités sont disponibles dans votre propre installation et dans [Gateway Cloud](/fr/guide/gateway/cloud). Pour Gateway Cloud, ajoutez `--cloud` aux commandes `account` et utilisez `cloud rpc` au lieu de `rpc`.

## Règles applicables à un compte {#rules}

Un compte placé dans un pool doit être le vôtre. Lorsque vous le connectez, vous déclarez que ces deux conditions sont remplies :

- Le compte vous appartient.
- Les conditions du fournisseur vous autorisent à utiliser le compte par l’intermédiaire d’une passerelle.

La passerelle enregistre l’auteur et la date de cette déclaration. Elle ne peut pas la vérifier, alors lisez d’abord les conditions. Le fournisseur peut modifier ses règles ou suspendre un compte qui ne les respecte pas.

- Seules vos propres clés virtuelles et celles des comptes de service que vous avez créés peuvent utiliser le compte. Personne d’autre ne peut l’utiliser, pas même un administrateur ou le propriétaire de l’installation. Ils peuvent seulement consulter son état et le supprimer.
- La passerelle utilise uniquement des API documentées du fournisseur, avec une clé d’API que vous créez à cet effet. Elle n’utilise jamais la connexion enregistrée par un autre outil.

### Abonnements avec un préréglage {#subscriptions}

| Service                     | Formats d’API             | Règles du fournisseur                                                                                                                                                   |
| --------------------------- | ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `opencode-go`               | Chat, Responses, Messages | Pour les requêtes habituelles des agents de programmation. La passerelle envoie l’identifiant de session et le `User-Agent` de votre client, comme l’exige OpenCode Go. |
| `minimax-m-plan`            | Chat, Responses, Messages | Pour un usage individuel et interactif dans des outils compatibles avec le format OpenAI ou Anthropic. Ne partagez pas la clé.                                          |
| `kimi-code`, `kimi-code-cn` | Chat, Responses, Messages | Pour un usage interactif uniquement. Ne modifiez pas le `User-Agent` de votre client et ne donnez pas accès à d’autres personnes.                                       |
| `synthetic`                 | Chat, Messages            | Ne partagez pas le compte.                                                                                                                                              |
| `stepfun-step-plan`         | Chat, Messages            | Pour les outils et les agents de programmation.                                                                                                                         |
| `ollama-cloud`              | Chat, Responses, Messages | Ne créez pas plusieurs comptes pour contourner une limite.                                                                                                              |

Il n’existe pas de préréglage pour le GLM Coding Plan de Z.AI ni pour le Coding Plan et le Token Plan d’Alibaba Cloud. Ces fournisseurs n’autorisent leurs forfaits que dans les outils qu’ils indiquent, ou n’autorisent pas les applications personnalisées.

Un pool peut aussi contenir un compte facturé au jeton, par exemple `openai` ou `openrouter`. Par défaut, la passerelle n’utilise un tel compte que si aucun abonnement ne peut répondre.

## Connecter un compte {#connect}

`account connect` ne nécessite à lui seul que l’autorisation `manage_keys`. La recherche de l’étape 1, la vérification gratuite, l’état et les autres commandes `account` nécessitent aussi `view`. L’alias nécessite `manage`, et la clé virtuelle nécessite `manage` et `use`. Commencez par [enregistrer une connexion](/fr/guide/gateway/cli#saved-login).

1. Recherchez le service et lisez la politique du fournisseur à l’adresse indiquée dans `Policy` :

   ```bash
   printf '%s\n' '{"Query":"opencode"}' |
     delino-gateway rpc catalog.search --input - --json |
     jq '.[] | select(.KeyURL) | {ID, Kind, KeyURL, Policy: .References.Policy}'
   ```

2. Connectez le compte. La commande vous demande votre déclaration, ouvre la page où vous créez la clé, puis lit la clé sans l’afficher :

   ```bash
   delino-gateway account connect opencode-go --name go-1 --pool plans --open
   ```

   La commande ajoute les fournisseurs manquants, enregistre la clé une seule fois pour tous les formats d’API du service et ajoute le compte au pool. Si une étape échoue, rien ne change. La commande attend ensuite jusqu’à 30 secondes le résultat d’une vérification gratuite de la clé.

3. Répétez l’étape 2 avec un `--name` différent pour chaque compte.
4. Associez un alias au pool. Si vous connectez un autre compte plus tard, l’alias l’utilise sans que vous ayez rien à modifier.

   ```bash
   printf '%s\n' '{"Name":"coding","Routes":[{"Pool":"plans","Model":"glm-5.3"}]}' |
     delino-gateway rpc alias.set --input -
   ```

5. [Connectez un agent de programmation](/fr/guide/gateway/applications#coding-agents) à l’alias, ou [émettez une clé virtuelle](/fr/guide/gateway/virtual-keys). Émettez la clé vous-même : une clé qu’une autre personne a émise pour vous ne peut pas utiliser vos comptes.

Dans la console, ouvrez **Comptes** et sélectionnez **+ Connecter un compte**. Le formulaire ne propose que les abonnements. Pour les autres services, utilisez la CLI. Pour associer un alias au pool, sélectionnez **Pool de comptes** sous **Router vers** dans le [formulaire d’alias](/fr/guide/gateway/routing#bind).

### Résultat de la vérification {#result}

| Résultat     | Signification                                                                                                                                                                                                             |
| ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `connected`  | Le fournisseur a accepté la clé.                                                                                                                                                                                          |
| `unverified` | La clé est enregistrée, mais il n’est pas encore confirmé que le fournisseur l’accepte. Consultez `account status` plus tard. Sans l’autorisation `view`, la commande ne peut pas vérifier la clé et affiche ce résultat. |
| `rejected`   | La clé est enregistrée, mais le fournisseur l’a refusée. [Remplacez la clé](#manage).                                                                                                                                     |
| `failed`     | La passerelle n’a rien enregistré. La sortie en indique la raison.                                                                                                                                                        |

`--test` envoie une courte requête réelle avec le compte. Cela peut entraîner des frais et nécessite les autorisations `view`, `manage` et `use`. Sélectionnez le modèle avec `--test-model`. Si le fournisseur refuse la clé, le résultat est `rejected` et l’étape suivante est `reconnect`.

La sortie indique aussi les étapes suivantes. `add_models` signifie que la passerelle ne connaît aucun modèle du compte. Si le fournisseur autorise `/v1/models`, cette étape propose `model.sync`. Pour un autre fournisseur, ajoutez chaque modèle et son tarif avec [`model.set`](/fr/guide/gateway/providers#models).

### Façons de fournir la clé {#key-input}

La commande n’accepte jamais la clé en argument, ne l’affiche jamais et ne l’écrit jamais dans un fichier. Sans option, elle utilise la première méthode disponible dans ce tableau :

| Méthode                       | Comportement                                                                                                                                                                                                                                                                                     |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `DELINO_GATEWAY_PROVIDER_KEY` | Lit la clé dans la variable d’environnement.                                                                                                                                                                                                                                                     |
| Terminal, ou `--open`         | Affiche l’adresse de la page où vous créez la clé, puis lit la clé sans l’afficher. `--open` ouvre aussi la page.                                                                                                                                                                                |
| `--stdin`                     | Lit une clé depuis un tube, par exemple depuis un gestionnaire de secrets.                                                                                                                                                                                                                       |
| `--oauth`                     | Uniquement pour `openrouter` : vous approuvez une nouvelle clé chez OpenRouter, au lieu d’en copier une.                                                                                                                                                                                         |
| `--local-form`                | Ouvre sur `127.0.0.1` une page où vous collez la clé. Son adresse est aléatoire, elle accepte un seul envoi et se ferme après 10 minutes. Un agent d’IA ne peut pas y voir la clé. Sous Linux, dans les versions ultérieures à la 0.7.4, seuls votre utilisateur et root peuvent ouvrir la page. |

Dans le terminal ou sur la page, vous confirmez vous-même la déclaration relative au compte. Avec les autres méthodes, ajoutez `--own-account`. `--no-browser` affiche une adresse sans l’ouvrir.

Pour OpenRouter, vous pouvez proposer une limite de dépenses et une date d’expiration pour la nouvelle clé :

```bash
delino-gateway account connect openrouter --name router --pool plans --oauth \
  --key-limit 20 --key-expiration 30-days
```

`--key-limit` et `--key-expiration` définissent des valeurs uniquement pour la connexion à OpenRouter. Dans les versions ultérieures à la 0.7.3, la commande les refuse si la clé provient d’une autre méthode, et n’enregistre rien.

Sur un ordinateur distant, ajoutez `--no-callback` et saisissez le code qu’OpenRouter affiche.

### Connecter plusieurs comptes {#batch}

`--batch` lit jusqu’à 64 comptes d’un même service depuis l’entrée standard. La commande vérifie d’abord toutes les lignes, puis connecte chaque compte séparément.

```sh
delino-gateway account connect opencode-go --pool plans --batch --own-account < <accounts-file>
```

Chaque ligne est de la forme `<name>=<key>` ou contient un objet JSON :

```text
go-1=<provider-key>
{"Name":"go-2","Secret":"<provider-key>","Tier":1,"Plan":{"Name":"Go"}}
```

Créez le fichier dans un emplacement protégé et supprimez-le ensuite.

Dans les versions ultérieures à la 0.7.3, si vous interrompez la commande, elle n’effectue plus aucun appel et indique chaque compte restant comme `failed` avec le code `not_attempted`.

## Modifier un pool {#pool}

Dans la console, ouvrez **Comptes** et sélectionnez **Modifier le pool**. Avec la CLI, `pool.set` remplace l’intégralité du pool :

```bash
printf '%s\n' '{
  "Name": "plans",
  "Strategy": "reset_soonest",
  "Members": [{"Key": "go-1"}, {"Key": "go-2"}, {"Key": "router", "Tier": 1}],
  "Models": {"glm": ["glm-5.3", "hf:zai-org/GLM-5.3"]}
}' | delino-gateway rpc pool.set --input -
```

- **Niveau :** La passerelle n’utilise un compte d’un niveau supérieur que si aucun compte d’un niveau inférieur ne peut répondre. Une session revient lorsqu’un niveau inférieur est de nouveau disponible. La valeur par défaut est 0 pour un abonnement et 1 pour un compte facturé au jeton.
- **Modèles :** Les fournisseurs peuvent donner des noms différents à un même modèle. `Models` associe le nom utilisé par vos routes aux noms des fournisseurs. Un compte utilise le premier nom que son fournisseur propose.
- **Limites :** Un pool peut contenir 64 comptes et 256 noms dans `Models`. Un niveau est un nombre compris entre 0 et 100.

`Strategy` sélectionne le compte d’un niveau pour une nouvelle session :

| Stratégie                    | Libellé dans la console                     | Compte utilisé en premier                                                                                                                                                                |
| ---------------------------- | ------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `reset_soonest` (par défaut) | **Réinitialisation la plus proche d’abord** | Le compte dont la [fenêtre d’utilisation](#usage) se réinitialise le plus tôt et qui dispose encore d’un quota. Un compte dont une fenêtre est épuisée vient en dernier dans son niveau. |
| `balanced`                   | **Équilibrée**                              | Le compte inutilisé depuis le plus longtemps.                                                                                                                                            |
| `ordered`                    | **Ordre de la liste**                       | Le premier compte de la liste.                                                                                                                                                           |

Pour modifier l’ordre de la liste dans la console, sélectionnez **Ordre de la liste** dans **Modifier le pool**, puis utilisez **Monter** et **Descendre**. Cette fonction nécessite la version 0.10.1 ou ultérieure. Avec la CLI, l’ordre de `Members` est l’ordre de la liste.

Une [session](/fr/guide/gateway/routing#sessions) existante reste sur son compte tant que celui-ci peut répondre. Le [basculement](/fr/guide/gateway/routing#fallback) et les [clés bloquées](/fr/guide/gateway/routing#blocked-keys) fonctionnent comme pour les autres routes. Tous les formats d’API d’un compte partagent son quota et son blocage.

Un compte peut avoir plusieurs fournisseurs, un pour chaque URL de base du service. La passerelle utilise le premier fournisseur opérationnel qui propose le modèle et que la clé virtuelle et les limites autorisent. Si ce fournisseur échoue, le fournisseur suivant du même compte peut répondre à la requête.

Une route avec `Pool` peut aussi définir `Model`, `Priority`, `TimeoutSeconds`, `Context`, `Features` et des tarifs. Elle ne peut pas définir `Provider`, `Key`, `Weight`, `KeyPriority`, `Region`, `Version` ni `RetentionDays`. Un alias avec `LocalOnly` ne peut pas utiliser de pool.

Un même alias peut contenir les pools de plusieurs personnes. Chacune n’accède qu’à son propre pool. Seul le propriétaire peut créer ou modifier un pool. Un administrateur peut le supprimer. Lorsque vous [restaurez une sauvegarde](/fr/guide/gateway/backup-upgrade#restore), les pools des autres personnes restent dans leur état actuel.

## Consulter le forfait et l’utilisation {#usage}

```bash
delino-gateway account list
delino-gateway account status go-1
```

Dans la console, **Comptes** affiche les mêmes données : les comptes disponibles, la prochaine réinitialisation, l’utilisation de chaque fenêtre et la comparaison avec le prix du forfait.

| État                | Signification                                                                                                                              |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| `active`            | Le compte peut répondre aux requêtes.                                                                                                      |
| `waiting_for_reset` | Une limite du fournisseur prend fin à l’heure indiquée dans `Until`.                                                                       |
| `exhausted`         | Le quota est épuisé et le fournisseur n’a pas indiqué d’heure de réinitialisation. La passerelle réessaie à l’heure indiquée dans `Until`. |
| `reconnect_needed`  | Le fournisseur a refusé la clé, la clé a expiré ou vous devez confirmer de nouveau le compte. [Remplacez la clé](#manage).                 |
| `unknown`           | Le compte n’a pas encore été utilisé et le fournisseur n’a transmis aucun rapport.                                                         |

### Fenêtres officielles et estimées {#windows}

Une fenêtre d’utilisation est une limite du forfait sur 5 heures, une journée, une semaine ou un mois.

- **Officielle :** Pour OpenCode Go et MiniMax M Plan, la passerelle lit avec votre clé l’API d’utilisation documentée du fournisseur. Elle l’interroge toutes les 5 minutes pendant que vous utilisez le compte et toutes les 30 minutes le reste du temps. Si le rapport indique que le quota est épuisé, la passerelle n’utilise plus le compte jusqu’à la réinitialisation.
- **Estimée :** Pour les autres forfaits, la passerelle additionne votre utilisation aux tarifs publics depuis le début de la fenêtre et compare la somme à `LimitUSD`. Elle ne voit pas votre utilisation dans d’autres outils. Une estimation ne bloque jamais un compte. Elle modifie seulement l’ordre dans le pool et peut déclencher une alerte. Sans `LimitUSD`, la part utilisée est inconnue.

### Décrire le forfait {#plan}

La passerelle a besoin du forfait et d’une date de renouvellement pour comparer le prix à votre utilisation. Ajoutez `--plan Go --renews 2027-01-15` à `account connect`, ou modifiez le forfait plus tard. Cet appel ne nécessite pas de clé :

```bash
printf '%s\n' '{
  "Name": "go-1",
  "Provider": "opencode-go",
  "Plan": {"Name": "Go", "CycleStart": "2027-01-15T00:00:00Z"}
}' | delino-gateway rpc credential.set --input -
```

- `catalog.search` affiche dans `Plans` les forfaits connus d’un service, avec leur prix et leurs fenêtres. Pour un autre forfait, utilisez `--fee` et, si le cycle de facturation dépasse un mois, `--cycle-months`.
- Avec `credential.set`, vous pouvez aussi saisir `Windows`. Chaque fenêtre possède un `Kind` (`five_hour`, `daily`, `weekly` ou `monthly`), un `Anchor` (`first_use`, `rolling`, `calendar` ou `cycle`) et un `LimitUSD` facultatif.
- `--key-expires` enregistre la date d’expiration de la clé de fournisseur en vue d’une alerte.

La valeur aux tarifs publics n’est pas un montant facturé par le fournisseur. Un forfait sans tarif public, par exemple Kimi Code, n’affiche aucune valeur tant que vous n’avez pas défini les tarifs avec `model.set`.

### Lire les données avec un programme {#data}

`account.usage` renvoie les mêmes données au format JSON. Pour le compte d’une autre personne, `Details` vaut `null`. Pour le pool d’une autre personne, `DepletedAt` vaut `null` et, dans les versions ultérieures à la 0.7.4, `NextReset` vaut aussi `null`.

```bash
delino-gateway rpc account.usage --json
```

| Champ                  | Signification                                                                                                                                                                                                                                                                                                         |
| ---------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Details.ListValueUSD` | Valeur de votre utilisation aux tarifs publics depuis `Details.Since`. Elle n’inclut pas les montants facturés que le fournisseur indique. Elle vaut `null` si aucune des requêtes n’avait de tarif public.                                                                                                           |
| `Details.Ratio`        | `ListValueUSD` divisé par le prix du forfait.                                                                                                                                                                                                                                                                         |
| `Details.ModelListAt`  | Dernière fois qu’un fournisseur a renvoyé la liste de ses modèles pour la clé actuelle. Vaut `null` s’il n’y a pas encore eu de liste pour cette clé.                                                                                                                                                                 |
| `DepletedAt` d’un pool | Moment où plus aucun compte n’aura de quota disponible si vous continuez au même rythme. Vaut `null` si une fenêtre d’utilisation est réinitialisée ou si un compte bloqué redevient disponible avant ce moment, ou si des données manquent. Un moment déjà passé signifie que le quota est probablement déjà épuisé. |

## Recevoir une alerte {#alerts}

Ces règles enregistrent une alerte lorsque la moitié d’un pool ne peut pas répondre, lorsque le quota sera épuisé dans les 24 heures, 7 jours avant l’expiration d’une clé et 3 jours avant un renouvellement :

```bash
printf '%s\n' '{"Rules": [
  {"Name": "pool half down", "Kind": "pool", "Threshold": 50},
  {"Name": "pool runs out", "Kind": "pool", "Metric": "depletion", "Threshold": 24},
  {"Name": "keys", "Kind": "credential", "Threshold": 7},
  {"Name": "renewals", "Kind": "renewal", "Threshold": 3}
]}' | delino-gateway rpc monitor.configure --input -
```

`monitor.configure` remplace toutes les règles et toutes les entrées d’état publiques. Consultez-les d’abord avec `monitor.get`, puis ajoutez vos entrées `Rules` et `Publish` existantes aux données envoyées. Lisez les alertes avec `monitor.get`, ou ajoutez un [webhook](/fr/guide/gateway/monitoring#alerts). La règle de type `credential` enregistre aussi une alerte lorsqu’un compte a besoin d’une nouvelle clé.

## Remplacer une clé ou supprimer un compte {#manage}

```bash
delino-gateway account reconnect go-1
delino-gateway account remove go-1
```

- `reconnect` remplace la clé, met fin au blocage et conserve le pool et le forfait. Les [façons de fournir la clé](#key-input) sont les mêmes, sauf `--batch`. Dans la console, sélectionnez **Reconnecter**.
- `remove` supprime la clé de la passerelle et retire le compte de ses pools. La clé reste valide chez le fournisseur, supprimez-la donc aussi chez lui.
- Après une récupération de mot de passe, la passerelle vous demande de confirmer de nouveau chaque compte. Utilisez `reconnect` avec `--own-account`.

## Étapes suivantes

- [Connecter un agent de programmation](/fr/guide/gateway/applications#coding-agents) explique comment utiliser l’alias dans Claude Code, Codex ou OpenCode.
- [Exploiter avec un agent d’IA](/fr/guide/gateway/ai-agents) explique comment laisser un agent connecter des comptes sans voir les clés.
- [Dépannage](/fr/guide/gateway/troubleshooting#denied) explique pourquoi un compte ou un pool n’a pas répondu à une requête.
