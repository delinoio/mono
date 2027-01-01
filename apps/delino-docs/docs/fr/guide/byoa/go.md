# Paquets Go

Un programme Go peut exécuter les agents directement, sans la commande `byoa`. Les paquets se trouvent dans le module `github.com/delinoio/mono`.

| Paquet                                           | Contenu                                                                          |
| ------------------------------------------------ | -------------------------------------------------------------------------------- |
| `github.com/delinoio/mono/go/byoa/agent`         | L’interface `Driver`, le type `Execution` pour une exécution et le type d’erreur |
| `github.com/delinoio/mono/go/byoa/codex`         | Le pilote de Codex                                                               |
| `github.com/delinoio/mono/go/byoa/claude`        | Le pilote de Claude Code                                                         |
| `github.com/delinoio/mono/go/byoa/acp`           | Les pilotes de Grok Build, d’Antigravity CLI et d’OpenCode                       |
| `github.com/delinoio/mono/go/byoa/serve`         | Le serveur du protocole et sa politique                                          |
| `github.com/delinoio/mono/protos/delino/byoa/v1` | Les messages, sous le nom de paquet `byoav1`                                     |

## Installation

Le module ne possède aucune étiquette de version exploitable par Go. Utilisez le commit d’une version publiée. Voici celui de `byoa@0.3.0` :

```sh
go get github.com/delinoio/mono/go/byoa/claude@f47a754bd2b1e132e4176856b0690074a22e1ef8
```

Vous devez disposer de Go 1.26.1 ou d’une version ultérieure. Les paquets peuvent changer sans préavis dans un commit ultérieur. Consultez donc les modifications avant de les mettre à jour.

## Exécuter un agent

Ce programme soumet une seule invite à Claude Code dans le répertoire actuel, affiche la réponse et refuse chaque demande d’autorisation :

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/claude"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, agent.ProtoError(err).GetCode(), err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	directory, err := os.Getwd()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	driver := claude.New("", log)
	defer driver.Close()

	var execution *agent.Execution
	execution = agent.NewExecution(driver, agent.RunRequest{
		Prompt:    "Explain this repository",
		Directory: directory,
	}, func(event *byoav1.RunEvent) {
		if chunk := event.GetMessageChunk(); chunk != nil {
			fmt.Print(chunk.GetText())
		}
		if request := event.GetPermissionRequest(); request != nil {
			go reject(execution, request)
		}
	})
	outcome, err := execution.Run(ctx)
	if err != nil {
		return err
	}
	fmt.Println("\n" + outcome.String())
	return nil
}

func reject(execution *agent.Execution, request *byoav1.PermissionRequest) {
	for _, option := range request.GetOptions() {
		if option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
			_ = execution.Answer(request.GetPermissionRequestId(), option.GetOptionId())
			return
		}
	}
}
```

- Le premier argument de `claude.New` est le chemin absolu de l’exécutable. S’il est vide, le pilote [recherche le programme](/fr/guide/byoa/agents#search).
- Les autres pilotes sont `codex.New`, `acp.NewGrok`, `acp.NewAntigravity` et `acp.NewOpenCode`. Ils acceptent les mêmes arguments.
- La fonction de traitement des événements reçoit un événement à la fois, dans l’ordre. Elle ne doit pas appeler les méthodes de l’objet `Execution`. C’est pourquoi, dans cet exemple, la réponse est envoyée depuis une autre goroutine.
- Annulez le contexte pour arrêter l’exécution. `Run` renvoie alors `context.Canceled`.
- Appelez `Close` sur le pilote lorsque vous n’en avez plus besoin. Cette méthode arrête les processus de l’agent.

## RunRequest

| Champ                       | Signification                                                                                                      |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `Prompt`                    | L’invite.                                                                                                          |
| `Directory`                 | Un chemin absolu sans liens symboliques. Utilisez `filepath.EvalSymlinks` pour un chemin fourni par l’utilisateur. |
| `AutoApprove`               | L’agent agit sans poser de questions.                                                                              |
| `AllowCodexPersistentRules` | Propose des options d’approbation permanente des préfixes de commandes Codex. La valeur par défaut est `false`.    |
| `SessionID`                 | Reprend une session. Si ce champ est vide, une nouvelle session démarre.                                           |
| `Model`                     | Le modèle de l’agent. Si ce champ est vide, le modèle par défaut est sélectionné.                                  |

**Avertissement :** Les pilotes ne vérifient l’application d’aucune politique. Votre programme doit déterminer les répertoires qu’il autorise. Si un identifiant de session ou un modèle provient d’une source externe, vérifiez l’identifiant de session avec `agent.ValidSessionID` et le modèle avec `agent.ValidIdentifier`, car ils sont transmis à l’agent en tant qu’arguments.

## État et connexion

- `driver.Status(ctx)` renvoie l’[état de l’agent](/fr/guide/byoa/protocol#agent-status).
- `driver.Login(ctx, method, progress)` lance la procédure de connexion de l’agent et attend qu’elle se termine. La fonction `progress` reçoit la page ou le code à présenter à l’utilisateur. Les pilotes de Claude Code et d’OpenCode renvoient une erreur, car l’utilisateur se connecte directement depuis l’agent.
- `driver.Logout(ctx)` déconnecte l’agent pour tous les programmes.

## Erreurs

Une erreur de pilote est de type `*agent.Error` et comporte les champs `Code`, `Message` et `RetryTime`. `agent.ProtoError(err)` convertit chaque erreur en message d’erreur du protocole et masque le texte des erreurs inconnues. Consultez [la liste de tous les codes d’erreur](/fr/guide/byoa/troubleshooting#error-codes).

## Étapes suivantes

- [Exécutions et autorisations](/fr/guide/byoa/runs) décrit le déroulement d’une exécution.
- [Protocole et transports](/fr/guide/byoa/protocol) décrit les événements.
