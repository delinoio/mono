// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

func main() {
	if err := lease(); err != nil {
		slog.Error("database fixture failed", "error", err)
		os.Exit(1)
	}
}

func lease() error {
	admin := os.Getenv("DATABASE_URL")
	name := "console_e2e_" + rand.Text()
	child, err := dbtesturl.ChildWithPassfile(admin, name, os.TempDir())
	if err != nil {
		return err
	}
	exec := func(statement string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := dbfixture.Connect(ctx, admin)
		if err != nil {
			return errors.New("cannot connect to the Postgres admin database")
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, statement); err != nil {
			return errors.New("Postgres failed to execute " + statement)
		}
		return nil
	}
	identifier := pgx.Identifier{name}.Sanitize()
	if err := exec("CREATE DATABASE " + identifier); err != nil {
		return err
	}
	err = json.NewEncoder(os.Stdout).Encode(child)
	if err == nil {
		_, err = io.Copy(io.Discard, os.Stdin)
	}
	return errors.Join(err, exec("DROP DATABASE "+identifier+" WITH (FORCE)"))
}
