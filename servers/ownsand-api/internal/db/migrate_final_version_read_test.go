// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3/database"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

var errFinalVersionRead = errors.New("synthetic final schema version read failure")

// failingLatestVersionStore fails the read of the latest schema version, which
// goose runs after it committed the pending migrations.
type failingLatestVersionStore struct {
	database.Store
}

func (failingLatestVersionStore) GetLatestVersion(context.Context, database.DBTxConn) (int64, error) {
	return 0, errFinalVersionRead
}

var errListMigrations = errors.New("synthetic applied version list failure")

// failingListStore fails the list of applied versions, which goose reads
// before it runs any migration.
type failingListStore struct {
	database.Store
}

func (failingListStore) ListMigrations(context.Context, database.DBTxConn) ([]*database.ListMigrationsResult, error) {
	return nil, errListMigrations
}

func failFinalVersionRead(store database.Store) database.Store {
	return failingLatestVersionStore{Store: store}
}

// appliedRecord is one db_migration_applied log record.
type appliedRecord struct {
	Version  int64  `json:"version"`
	Name     string `json:"name"`
	Duration *int64 `json:"duration_ms"`
}

func appliedRecords(t *testing.T, logs *bytes.Buffer) []appliedRecord {
	t.Helper()
	var records []appliedRecord
	decoder := json.NewDecoder(logs)
	for decoder.More() {
		var record struct {
			appliedRecord
			Message string `json:"msg"`
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Message == "db_migration_applied" {
			records = append(records, record.appliedRecord)
		}
	}
	return records
}

func appliedVersionsOf(records []appliedRecord) []int64 {
	versions := make([]int64, 0, len(records))
	for _, r := range records {
		versions = append(versions, r.Version)
	}
	return versions
}

func TestMigrateLogsCommittedVersionsWhenFinalVersionReadFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	want := embeddedVersions(t)[2:] // pending: everything after version 1

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	err = d.MigrateWithStore(ctx, logger, 0, failFinalVersionRead)
	if !errors.Is(err, errFinalVersionRead) {
		t.Fatalf("migrate error = %v, want the final version read failure", err)
	}
	if !strings.HasPrefix(err.Error(), "apply migrations: ") {
		t.Errorf("migrate error = %q, want the apply migrations prefix", err)
	}
	// The faulted run committed every pending migration.
	if got := appliedVersions(t, ctx, d); !slices.Equal(got, embeddedVersions(t)) {
		t.Fatalf("recorded versions = %v, want %v", got, embeddedVersions(t))
	}
	records := appliedRecords(t, &logs)
	if got := appliedVersionsOf(records); !slices.Equal(got, want) {
		t.Fatalf("logged versions = %v, want each committed version once: %v", got, want)
	}
	for _, r := range records {
		if r.Name == "" {
			t.Errorf("record for version %d has no migration name", r.Version)
		}
	}

	// A retry on the migrated schema has nothing pending and logs nothing.
	logs.Reset()
	if err := d.Migrate(ctx, logger); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := appliedRecords(t, &logs); len(got) != 0 {
		t.Errorf("retry logged %v, want no applied records", got)
	}
}

func TestMigrateLogsNoVersionWhenTheRunCommitsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	// The list of applied versions fails before goose runs any migration.
	err = d.MigrateWithStore(ctx, logger, 0, func(store database.Store) database.Store {
		return failingListStore{Store: store}
	})
	if !errors.Is(err, errListMigrations) {
		t.Fatalf("migrate error = %v, want the list failure", err)
	}
	if got := appliedRecords(t, &logs); len(got) != 0 {
		t.Errorf("logged %v, want no applied records for a run that committed nothing", got)
	}
	if got := appliedVersions(t, ctx, d); !slices.Equal(got, embeddedVersions(t)[:2]) {
		t.Errorf("recorded versions = %v, want only the versions up to 1", got)
	}
}

func TestMigrateLogsEachCommittedVersionOnceWithoutFault(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	want := embeddedVersions(t)[2:]

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	if err := d.MigrateWithStore(ctx, logger, 0, func(s database.Store) database.Store { return s }); err != nil {
		t.Fatal(err)
	}
	records := appliedRecords(t, &logs)
	if got := appliedVersionsOf(records); !slices.Equal(got, want) {
		t.Fatalf("logged versions = %v, want %v", got, want)
	}
	for _, r := range records {
		if r.Duration == nil {
			t.Errorf("record for version %d has no duration_ms", r.Version)
		}
	}
}
