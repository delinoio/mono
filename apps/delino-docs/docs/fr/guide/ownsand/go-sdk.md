# SDK Go

Avec le SDK Go, un programme Go peut faire la même chose que la CLI : créer des bacs à sable, exécuter des commandes, copier des fichiers et consulter les appareils et les instantanés. Il est distribué sous licence Apache 2.0.

Un SDK TypeScript est disponible dans le dépôt de code source, mais il n’est pas publié sur npm dans cette version.

## Installation {#install}

Vous avez besoin de Go 1.26.1 ou d’une version ultérieure.

```sh
mkdir sandbox-example
cd sandbox-example
go mod init example.com/sandbox-example
go get github.com/delinoio/mono/go/ownsand
```

Le SDK n’a pas de tags de version. `go get` sélectionne le commit le plus récent du dépôt et l’inscrit dans `go.mod` sous la forme d’une version telle que `v0.0.0-<date>-<commit>`. Les compilations suivantes utilisent le même commit. Exécutez à nouveau `go get` pour le mettre à jour et testez votre programme après chaque mise à jour. Le SDK ne garantit pas la stabilité de son interface d’un commit à l’autre.

## Créer un client {#client}

```go
client, err := ownsand.New(ownsand.Options{})
```

Sans options, le client lit la clé API dans `OWNSAND_API_KEY` et l’identifiant de l’organisation dans `OWNSAND_ORG`. `New` renvoie `ownsand.ErrNoCredential` en l’absence d’identifiant d’accès, tandis que les appels nécessitant une organisation renvoient `ownsand.ErrNoOrganization`.

| Option           | Valeur par défaut               | Signification                                                                           |
| ---------------- | ------------------------------- | --------------------------------------------------------------------------------------- |
| `APIKey`         | `OWNSAND_API_KEY`               | Clé API de l’organisation ou personnelle                                                |
| `OrganizationID` | `OWNSAND_ORG`                   | Organisation utilisée pour tous les appels                                              |
| `Transport`      | `ownsand.TransportAuto`         | `TransportAuto`, `TransportPeerToPeer` ou `TransportRelay`                              |
| `Logger`         | Aucune journalisation           | `*slog.Logger`. Ne reçoit jamais d’identifiants, de commandes ni de contenu de fichiers |
| `HTTPClient`     | Client du SDK                   | Votre propre `*http.Client`                                                             |
| `BaseURL`        | `https://ownsand.api.delino.io` | Adresse de l’API OwnSand                                                                |

Un client peut être utilisé de manière concurrente sans risque. Créez un client pour votre programme.

Le SDK ne lit pas `OWNSAND_TRANSPORT`. Seule la CLI le fait.

## Exemple complet {#example}

Ce programme crée un bac à sable, écrit un fichier, exécute une commande et supprime le bac à sable. Il nécessite un appareil disposant d’une image de base Linux.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	client, err := ownsand.New(ownsand.Options{})
	if err != nil {
		return err
	}

	sb, err := client.CreateSandbox(ctx, ownsand.CreateSandboxParams{
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		Resources: ownsand.Resources{VCPUCount: 2, MemoryMiB: 2048, DiskGiB: 10},
		IdleTTL:   30 * time.Minute,
		MaxTTL:    8 * time.Hour,
		Labels:    map[string]string{"purpose": "example"},
	})
	if err != nil {
		return err
	}
	defer sb.Close()
	defer func() {
		if _, err := sb.Delete(context.WithoutCancel(ctx)); err != nil {
			log.Printf("delete sandbox %s: %v", sb.ID(), err)
		}
	}()

	info, err := sb.WaitStable(ctx)
	if err != nil {
		return err
	}
	if info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		return fmt.Errorf("sandbox is %s (%s)", info.GetState(), info.GetEndReason())
	}

	if _, err := sb.WriteFile(ctx, "/tmp/notes.txt", strings.NewReader("hello\n"), ownsand.WriteOptions{Mode: 0o600}); err != nil {
		return err
	}
	result, err := sb.Exec(ctx, ownsand.ExecParams{
		Command: []string{"/bin/sh", "-c", "cat /tmp/notes.txt; uname -m"},
		Timeout: time.Minute,
		OnEvent: func(ev ownsand.ExecEvent) error {
			switch ev.Kind {
			case ownsand.ExecEventStdout:
				_, err := os.Stdout.Write(ev.Data)
				return err
			case ownsand.ExecEventStderr:
				_, err := os.Stderr.Write(ev.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.Kind != ownsand.ExecResultExited || result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the command did not succeed: %+v", result)
	}
	return nil
}
```

Enregistrez-le sous le nom `main.go`. Définissez ensuite `OWNSAND_API_KEY` et `OWNSAND_ORG`, puis exécutez :

```sh
go mod tidy
go run .
```

Le programme affiche `hello` et l’architecture du bac à sable.

## Bacs à sable {#sandboxes}

`CreateSandbox` vérifie les paramètres, envoie la requête et renvoie une référence au bac à sable. Si la réponse se perd sur le réseau, la méthode renouvelle la requête avec le même identifiant pendant 60 secondes au maximum, ce qui évite de créer un deuxième bac à sable.

- Appelez `WaitStable` avant d’utiliser le bac à sable. La méthode se termine lorsque le bac à sable est en cours d’exécution, en pause, en échec ou supprimé. Elle n’impose aucun délai maximal : utilisez donc un contexte avec une échéance.
- Si vous omettez `MaxTTL` ou lui attribuez la valeur 0, le bac à sable n’a [aucune durée de vie maximale](/fr/guide/ownsand/sandboxes#no-maximum-ttl). `IdleTTL` est toujours obligatoire.
- Comparez toujours l’état à `SANDBOX_STATE_RUNNING`. `WaitStable` ne renvoie pas d’erreur lorsqu’un bac à sable est en échec.
- Définissez `Priority` et `MaxQueueWait` sur `CreateSandboxParams` pour mettre les requêtes en file d’attente lorsque la capacité est temporairement indisponible. Appelez `CreateSandboxParams.WarmPoolRequest` pour construire une requête `CreateWarmPoolRequest` correspondante.
- `client.Sandbox("", sandboxID)` renvoie `(*Sandbox, error)` pour un bac à sable existant.
- `Pause`, `Resume`, `Snapshot`, `Get` et `Delete` sont des méthodes de cette référence.
- `Close` ferme la connexion à l’appareil. Cette méthode ne supprime pas le bac à sable et n’arrête pas les commandes.

Une même référence permet d’exécuter simultanément plusieurs commandes et opérations sur les fichiers.

## Commandes {#commands}

`Exec` se termine à la fin de la commande. `OnEvent` reçoit la sortie pendant l’exécution de la commande.

| `result.Kind`            | Signification                                                                      |
| ------------------------ | ---------------------------------------------------------------------------------- |
| `ExecResultExited`       | La commande s’est terminée. Consultez `ExitCode` ou `Signal`, ainsi que `TimedOut` |
| `ExecResultFailed`       | La commande n’a pas pu démarrer. Consultez `FailureReason` et `FailureMessage`     |
| `ExecResultSandboxEnded` | Le bac à sable s’est arrêté avant la fin de la commande. Consultez `EndReason`     |

- Un code de sortie différent de 0 est un résultat, pas une erreur.
- Si `Incomplete` vaut true, une partie de la sortie a été perdue.
- Si vous annulez le contexte ou si `OnEvent` renvoie une erreur, `Exec` se termine, mais la commande continue de s’exécuter dans le bac à sable. Utilisez `Timeout` pour arrêter une commande.
- Si le bac à sable est en pause, `Exec` attend qu’il reprenne, que votre contexte se termine ou que le bac à sable s’arrête. Il en va de même pour `AttachExec` avec une commande qui n’est pas terminée. Définissez `OnPaused` pour savoir quand l’attente commence.

Pour reprendre le suivi d’une commande depuis un autre processus, attribuez à `ExecID` un UUID de version 7 que vous conservez. Appelez ensuite `AttachExec` avec cet identifiant et le nombre d’octets que vous avez déjà reçus. L’appareil conserve le résultat et les 8 derniers Mio de chaque flux de sortie pendant 10 minutes après la fin de la commande.

## Fichiers {#files}

| Méthode          | Fonction                                                                                                              |
| ---------------- | --------------------------------------------------------------------------------------------------------------------- |
| `WriteFile`      | Écrire le contenu d’un `io.Reader` dans un fichier. `WriteOptions.Mode` définit les permissions (par défaut : `0644`) |
| `WriteFileBytes` | Écrire un `[]byte` dans un fichier                                                                                    |
| `ReadFile`       | Lire un fichier dans un `io.Writer` et renvoyer sa taille                                                             |
| `ReadFileBytes`  | Charger un fichier en mémoire                                                                                         |
| `ReadFileFrom`   | Transférer un fichier en flux continu depuis un décalage (`FileReadParams`), avec prise en charge de la reprise       |
| `OpenFileWrite`  | Ouvrir une poignée `*FileWrite` par blocs (`FileWriteParams`) pour des écritures en flux continu avec reprise         |

Les règles relatives aux chemins sont les mêmes que pour [la CLI](/fr/guide/ownsand/commands-and-files#copy-files).

## Autres ressources {#services}

Le client donne également accès à chaque groupe d’appels d’API. Les requêtes et les réponses sont définies dans le package `github.com/delinoio/mono/protos/delino/ownsand/v1`.

| Méthode                  | Ressources                                         | Clé API                      |
| ------------------------ | -------------------------------------------------- | ---------------------------- |
| `client.Sandboxes()`     | Bacs à sable                                       | Oui                          |
| `client.WarmPools()`     | Pools préchauffés                                  | Oui                          |
| `client.Snapshots()`     | Instantanés et modèles                             | Oui                          |
| `client.Devices()`       | Appareils et politique de version de l’agent       | Lecture seule                |
| `client.Billing()`       | État de la facturation                             | `GetStatus` uniquement       |
| `client.Organizations()` | Organisations                                      | Non (utilisateur uniquement) |
| `client.APIKeys()`       | Clés API de l’organisation                         | Non (utilisateur uniquement) |
| `client.DataPath()`      | Signalisation et relais de chemin de données dédié | Oui                          |

Cet exemple lit toutes les pages de la liste des appareils :

```go
var pageToken string
for {
	res, err := client.Devices().List(ctx, &ownsandv1.ListDevicesRequest{PageToken: pageToken})
	if err != nil {
		return err
	}
	for _, d := range res.GetDevices() {
		fmt.Println(d.GetDeviceId(), d.GetName(), d.GetState())
	}
	if pageToken = res.GetNextPageToken(); pageToken == "" {
		break
	}
}
```

## Erreurs {#errors}

Les erreurs de l’API sont des erreurs Connect. Consultez leur code avec `connect.CodeOf` du package `connectrpc.com/connect`.

```go
var dp *ownsand.DataPathError
switch {
case ownsand.IsBillingError(err):
	// Billing blocks the call. A person must correct it.
case errors.As(err, &dp):
	// The connection to the sandbox failed. The command may have run.
case connect.CodeOf(err) == connect.CodeUnavailable:
	// Temporary: no device is free, or the device is offline. Try again later.
default:
	// The same request would fail again.
}
```

- `validate.IsValidationError(err)` du package `github.com/delinoio/mono/go/ownsand/validate` renvoie true si un paramètre est incorrect. Dans ce cas, le SDK n’a envoyé aucune requête.
- Après une erreur `DataPathError`, vérifiez ce qui s’est passé avant de relancer une commande. Si `OutcomeUnknown` vaut true, le SDK ne peut pas déterminer si la commande s’est terminée.
- La page [Dépannage](/fr/guide/ownsand/troubleshooting) explique les messages.

## Étapes suivantes

- [Commandes et fichiers](/fr/guide/ownsand/commands-and-files) : comportement et limites des commandes.
- [Réseau](/fr/guide/ownsand/networking) : connexions directes et relais.
