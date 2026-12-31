# SDK Go

Le package Go `github.com/delinoio/mono/go/sandrun` permet d’utiliser les [sessions de développement](/fr/guide/sandrun/dev-sessions) depuis un programme Go. Il offre les mêmes fonctions que la CLI : créer une session, attendre, copier des fichiers, exécuter des commandes et télécharger les résultats.

Cette version ne propose pas de package npm pour SandRun.

## Installation

Vous avez besoin de Go 1.26.1 ou d’une version ultérieure.

```sh
go get github.com/delinoio/mono/go/sandrun
```

Le package n’a pas de tags de version. `go get` sélectionne le commit le plus récent et inscrit sa version exacte dans votre fichier `go.mod`, par exemple `v0.0.0-20261225032732-2846e2f89c48`. Votre build ne change pas tant que vous ne relancez pas `go get`. Un commit plus récent peut contenir des modifications incompatibles. Testez donc votre programme après une mise à jour.

`Sync` nécessite également `git` sur l’ordinateur qui exécute le programme.

## Identifiants

Définissez `APIKey` sur une [clé API personnelle](/fr/guide/sandrun/organization). La clé permet d’utiliser les sessions de développement d’une seule organisation. Les autres services du client, par exemple celui des profils d’exécuteur, la refusent avec le code `permission_denied`.

## Exemple

Ce programme crée une session avec le profil `linux-dev`, copie le répertoire courant, exécute les tests et télécharge le répertoire `dist`. Il lit la clé et l’identifiant de l’organisation dans les variables d’environnement.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	org := os.Getenv("SANDRUN_ORG")
	client, err := sandrun.New(sandrun.Options{APIKey: os.Getenv("SANDRUN_API_KEY")})
	if err != nil {
		return err
	}

	profileID := ""
	for p, err := range client.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}) {
		if err != nil {
			return err
		}
		if p.GetName() == "linux-dev" {
			profileID = p.GetRunnerProfileId()
		}
	}
	if profileID == "" {
		return fmt.Errorf("no dev session profile has the name linux-dev")
	}

	created, err := client.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId:  org,
		RunnerProfileId: profileID,
		Label:           "go-sdk",
	}))
	if err != nil {
		return err
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	defer client.DevSessions().DeleteDevSession(context.WithoutCancel(ctx), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: org,
		DevSessionId:   id,
	}))

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	session, err := client.WaitDevSession(waitCtx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil {
		return err
	}
	if session.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return fmt.Errorf("the session ended: %s", session.GetEndReason())
	}

	if _, err := client.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: id, LocalDir: "."}); err != nil {
		return err
	}

	result, err := client.Exec(ctx, sandrun.ExecParams{
		OrganizationID: org,
		DevSessionID:   id,
		Command:        []string{"make", "test"},
		OnEvent: func(event sandrun.ExecEvent) error {
			switch event.Kind {
			case sandrun.ExecEventStdout:
				_, err := os.Stdout.Write(event.Data)
				return err
			case sandrun.ExecEventStderr:
				_, err := os.Stderr.Write(event.Data)
				return err
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("the tests did not pass: %s", result.Kind)
	}

	_, err = client.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: id, GuestPath: "dist", LocalPath: "dist-linux"})
	return err
}
```

Exécutez `go mod tidy` après avoir ajouté les imports.

## Fonctions

| Fonction                                                | Utilisation                                                                                                                                                   |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `sandrun.New(Options)`                                  | Crée un client. Définissez `APIKey`. `Logger` accepte un journaliseur `slog` pour les messages de débogage.                                                   |
| `client.DevSessions()`                                  | Renvoie le client généré avec tous les appels relatifs aux sessions de développement, par exemple `CreateDevSession` et `DeleteDevSession`                    |
| `client.AllDevSessionProfiles`, `client.AllDevSessions` | Parcourent toutes les pages d’une liste                                                                                                                       |
| `client.WaitDevSession`                                 | Attend que la session démarre ou se termine. Vérifie son état toutes les 2 secondes, sauf si vous définissez `Interval`. Fixez une échéance dans le contexte. |
| `client.Sync`                                           | Copie une arborescence de travail Git dans l’espace de travail                                                                                                |
| `client.Exec`                                           | Exécute une commande, envoie la sortie à `OnEvent` et renvoie le résultat                                                                                     |
| `client.AttachExec`                                     | Reprend la lecture de la sortie d’une commande à partir des positions indiquées                                                                               |
| `client.Download`                                       | Copie un fichier ou un répertoire vers un chemin local et remplace le contenu de ce chemin                                                                    |

La [documentation du package](https://pkg.go.dev/github.com/delinoio/mono/go/sandrun) répertorie tous les types et champs.

## Résultats et erreurs

- `Exec` ne renvoie une erreur que lorsqu’il ne peut pas obtenir le résultat. L’échec d’une commande ne génère pas d’erreur : vérifiez donc les champs `Kind` et `ExitCode` du résultat.
- `ExecResult.Incomplete` vaut true lorsqu’une partie de la sortie a été perdue.
- Si la connexion est interrompue, `Exec` se reconnecte et reprend la lecture à la bonne position. S’il ne peut pas reprendre la lecture, il renvoie une erreur `*sandrun.ExecStreamError` contenant l’`ExecID` et les positions à utiliser avec `AttachExec`. La commande peut toujours être en cours d’exécution dans la session.
- Les erreurs du serveur comportent un code. Lisez-le avec `connect.CodeOf(err)`, par exemple `connect.CodeFailedPrecondition` pour une session qui n’est pas en cours d’exécution.
- `sandrun.ErrSyncLocked` et `sandrun.ErrNotGitWorkTree` permettent d’identifier les erreurs courantes de `Sync`. `*sandrun.LimitError` répertorie les fichiers trop volumineux.
- Pour réessayer `CreateDevSession` après un résultat incertain, définissez `ClientRequestId` avec un UUID v7 dès le premier appel, puis réutilisez-le avec le même profil et le même libellé. Le nouvel essai renvoie la première session au lieu d’en créer une autre.

Lorsque le contexte prend fin, `Exec` arrête la lecture, mais la commande continue de s’exécuter dans la session. Pour arrêter la commande, définissez `Timeout` ou supprimez la session.

## Étapes suivantes

- La page [Sessions de développement](/fr/guide/sandrun/dev-sessions) explique les règles et les limites applicables aux fichiers et aux commandes.
