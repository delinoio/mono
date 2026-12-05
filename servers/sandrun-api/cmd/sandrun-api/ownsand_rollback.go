// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

const ownsandRollbackCommand = "ownsand-rollback"

func runOwnSandRollback(args []string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	databaseURL, directURL := rollbackDatabaseURLs(os.LookupEnv)
	result := ownSandRollback(ctx, args, databaseURL, directURL)
	fmt.Println(result)
	switch result {
	case "open", "fenced", "ready", "clear":
		return 0
	default:
		return 1
	}
}

// rollbackDatabaseURLs reads the database URLs of the helper. The server and
// this helper must use the same database target for the same configured
// values, so both normalize through config.DatabaseURLs. The helper needs no
// other application configuration.
func rollbackDatabaseURLs(lookup func(string) (string, bool)) (databaseURL, directURL string) {
	return config.DatabaseURLs(lookup)
}

// ownSandRollback reports fixed outcomes. Database errors may contain
// connection details and must never reach deployment output. directURL is
// the optional session-preserving URL, as for the server.
func ownSandRollback(ctx context.Context, args []string, databaseURL, directURL string) string {
	if len(args) == 0 || databaseURL == "" {
		return "database-error"
	}
	database, err := db.OpenWithDirect(ctx, databaseURL, directURL)
	if err != nil {
		return "database-error"
	}
	defer database.Close()

	switch args[0] {
	case "status":
		fenced, err := database.OwnSandTeardownFenced(ctx)
		if err != nil {
			return "database-error"
		}
		if fenced {
			return "fenced"
		}
		return "open"
	case "fence":
		if len(args) != 2 {
			return "invalid-command"
		}
		err = database.FenceOwnSandTeardown(ctx, args[1])
		switch {
		case errors.Is(err, db.ErrOwnSandRemovalDrain):
			return "drain-incomplete"
		case errors.Is(err, db.ErrOwnSandRemovalTokens):
			return "tokens-remain"
		}
	case "pending-cursor-start":
		return pendingResult(ctx, args, database.PendingCursorStarts)
	case "pending-surplus-claims":
		return pendingResult(ctx, args, database.PendingGitHubSurplusClaims)
	case "pending-renewal-recovery":
		return pendingResult(ctx, args, database.PendingRenewalRecoveries)
	case "cancel":
		if len(args) != 2 {
			return "invalid-command"
		}
		err = database.CancelOwnSandRollback(ctx, args[1])
	case "resume":
		err = database.ResumeOwnSandTeardown(ctx)
	default:
		return "invalid-command"
	}
	if err != nil {
		return "database-error"
	}
	return "ready"
}

// pendingResult runs a read-only probe. The deployment uses "pending" to
// reject a rollback target that cannot recover the retained state and treats
// every other outcome except "clear" as a failed verification. The probe
// takes no extra arguments.
func pendingResult(ctx context.Context, args []string, probe func(context.Context) (bool, error)) string {
	if len(args) != 1 {
		return "invalid-command"
	}
	pending, err := probe(ctx)
	switch {
	case err != nil:
		return "database-error"
	case pending:
		return "pending"
	default:
		return "clear"
	}
}
