// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtesturl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const passfileChildName = "fixture_test_0011223344556677"

// writeAdminPassfile writes a synthetic passfile for the ambient PGPASSFILE of
// the test and hides the other ambient authentication settings.
func writeAdminPassfile(t *testing.T, content string) string {
	t.Helper()
	isolatePGServiceEnv(t)
	t.Setenv("PGPASSWORD", "")
	path := filepath.Join(t.TempDir(), "admin-pgpass")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal("write the admin passfile failed")
	}
	t.Setenv("PGPASSFILE", path)
	return path
}

func TestChildWithPassfileErrorsOmitSecrets(t *testing.T) { //nolint:paralleltest // Not parallel: writeAdminPassfile changes the process environment.
	const secret = "fake-admin-secret"
	writeAdminPassfile(t, "127.0.0.1:5433:postgres:fixture:"+secret+"\n")
	admin := "postgres://fixture@127.0.0.1:5433/postgres"

	// A directory that does not exist makes the passfile write fail.
	_, err := ChildWithPassfile(admin, passfileChildName, filepath.Join(t.TempDir(), "missing"))
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "fixture@") {
		t.Errorf("want an error without credentials or hosts, got %v", err)
	}
	if _, err := ChildWithPassfile("mysql://fixture@127.0.0.1/x", passfileChildName, t.TempDir()); err == nil {
		t.Error("want an error for a URL that is not a PostgreSQL URL")
	}
}
