// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

func main() {
	if err := lease(os.Stdin, os.Stdout); err != nil {
		slog.Error("database fixture failed", "error", err)
		os.Exit(1)
	}
}

// lease creates the database of one e2e run, writes its URL to out and drops
// the database when in ends.
func lease(in io.Reader, out io.Writer) (err error) {
	admin := os.Getenv("DATABASE_URL")
	name := "console_e2e_" + rand.Text()
	// A passfile of the child URL holds the admin password, and TMPDIR can
	// outlive this process, so the file gets a directory that ends with the lease.
	dir, err := os.MkdirTemp("", "e2e-db-*")
	if err != nil {
		return fmt.Errorf("create the private temporary directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	child, err := dbtesturl.ChildWithPassfile(admin, name, dir)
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
	err = json.NewEncoder(out).Encode(child)
	if err == nil {
		_, err = io.Copy(io.Discard, in)
	}
	return errors.Join(err, exec("DROP DATABASE "+identifier+" WITH (FORCE)"))
}
