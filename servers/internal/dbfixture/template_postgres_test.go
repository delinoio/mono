// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

// The template tests run the fixture in helper processes of the test binary,
// because one process serializes its own template setup.
const (
	templateHelperAdminEnv = "DBFIXTURE_TEMPLATE_HELPER_ADMIN_URL"
	templateHelperKeyEnv   = "DBFIXTURE_TEMPLATE_HELPER_KEY"
	templateHelperHoldEnv  = "DBFIXTURE_TEMPLATE_HELPER_HOLD"
	templateTestPrefix     = "dbfixture_shared_"
	// templateHelperMigrating is the line that a helper prints when it
	// starts to migrate the template.
	templateHelperMigrating = "template helper: migrating"
)

// TestPostgresTemplateHelperProcess is the body of a helper process. It clones
// the template, building it when the server has none. With the hold variable,
// its migration keeps its connection to the template open until the parent
// writes a line, and then uses that connection.
func TestPostgresTemplateHelperProcess(t *testing.T) {
	if os.Getenv(templateHelperAdminEnv) == "" {
		t.Skip("runs only as a helper process of the template tests")
	}
	f := Fixture{
		EnvVar:      templateHelperAdminEnv,
		NamePrefix:  templateTestPrefix,
		TemplateKey: os.Getenv(templateHelperKeyEnv),
		Migrate: func(ctx context.Context, url string, _ int64) error {
			conn, err := Connect(ctx, url)
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close(context.Background()) }()
			fmt.Println(templateHelperMigrating)
			if os.Getenv(templateHelperHoldEnv) != "" {
				if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
					return fmt.Errorf("wait for the release of the migration: %w", err)
				}
			}
			_, err = conn.Exec(ctx, "CREATE TABLE migrated (id int)")
			return err
		},
	}
	conn, err := Connect(t.Context(), f.NewURL(t))
	if err != nil {
		t.Fatal("connect to the cloned database failed")
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "SELECT id FROM migrated"); err != nil {
		t.Fatal("cloned database is not migrated")
	}
}

// templateHelper is a running helper process.
type templateHelper struct {
	release   io.WriteCloser
	migrating chan struct{}
	done      chan struct{}
	// output and err are safe to read after done is closed.
	output strings.Builder
	err    error
}

func startTemplateHelper(ctx context.Context, t *testing.T, admin, key string, hold bool) *templateHelper {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPostgresTemplateHelperProcess$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), templateHelperAdminEnv+"="+admin, templateHelperKeyEnv+"="+key, templateHelperHoldEnv+"=")
	if hold {
		cmd.Env = append(cmd.Env, templateHelperHoldEnv+"=1")
	}
	release, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open the helper input: %v", err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open the helper output: %v", err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the helper: %v", err)
	}
	h := &templateHelper{release: release, migrating: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(h.done)
		migrated := false
		lines := bufio.NewScanner(output)
		for lines.Scan() {
			h.output.WriteString(lines.Text() + "\n")
			if !migrated && strings.Contains(lines.Text(), templateHelperMigrating) {
				migrated = true
				close(h.migrating)
			}
		}
		h.err = cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-h.done
	})
	return h
}

// wait waits for the helper to exit and reports whether it ran the migration.
func (h *templateHelper) wait(t *testing.T, name string) (migrated bool) {
	t.Helper()
	<-h.done
	if h.err != nil {
		t.Errorf("%s helper failed: %v\n%s", name, h.err, h.output.String())
	}
	select {
	case <-h.migrating:
		return true
	default:
		return false
	}
}

// templateServer is the test server of one template test: an observer session,
// a template key that no other run uses and two admin databases.
type templateServer struct {
	observer *pgx.Conn
	key      string
	template string
	admins   [2]string
}

func newTemplateServer(ctx context.Context, t *testing.T) templateServer {
	t.Helper()
	admin := os.Getenv(postgresTestEnvVar)
	if admin == "" {
		t.Skipf("%s is not set; skipping a Postgres-backed test", postgresTestEnvVar)
	}
	observer, err := Connect(ctx, admin)
	if err != nil {
		t.Fatal("connect observer session failed")
	}
	t.Cleanup(func() { _ = observer.Close(context.Background()) })

	var suffix [nameRandomBytes]byte
	_, _ = rand.Read(suffix[:])
	s := templateServer{observer: observer, key: hex.EncodeToString(suffix[:])}
	s.template = Fixture{NamePrefix: templateTestPrefix, TemplateKey: s.key}.templateName()
	t.Cleanup(func() { dropLeakedDatabase(t, observer, s.template) })
	for i := range s.admins {
		name := fmt.Sprintf("%sadmin%d_%s", templateTestPrefix, i, s.key)
		if _, err := observer.Exec(ctx, "CREATE DATABASE "+name); err != nil {
			t.Fatal("create admin database failed")
		}
		t.Cleanup(func() { dropLeakedDatabase(t, observer, name) })
		if s.admins[i], err = dbtesturl.ChildWithPassfile(admin, name, t.TempDir()); err != nil {
			t.Fatalf("derive admin URL: %v", err)
		}
	}
	return s
}

// TestPostgresTemplateIsBuiltOnceAcrossAdminDatabases proves that processes
// whose admin URLs name different databases of one server build one template:
// the second waits while the first migrates, and then clones its result.
func TestPostgresTemplateIsBuiltOnceAcrossAdminDatabases(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), setupTimeout)
	defer cancel()
	s := newTemplateServer(ctx, t)

	first := startTemplateHelper(ctx, t, s.admins[0], s.key, true)
	select {
	case <-first.migrating:
	case <-first.done:
		t.Fatalf("first helper finished without migrating: %v\n%s", first.err, first.output.String())
	}

	// The application name finds the sessions of the second helper.
	waiter := "dbfixture_waiter_" + s.key
	second := startTemplateHelper(ctx, t, dbtesturl.AppendParams(s.admins[1], "application_name="+waiter), s.key, false)
	// Release the first helper only after the second one waits for the
	// template lock, or has finished without waiting.
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for waiting := false; !waiting; {
		select {
		case <-second.done:
			t.Errorf("second helper did not wait for the migration of the first")
			waiting = true
		case <-poll.C:
			if err := s.observer.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = $1 AND wait_event_type = 'Lock' AND wait_event = 'advisory')", waiter).Scan(&waiting); err != nil {
				t.Fatalf("check for a waiting session: %v", err)
			}
		}
	}

	// The first helper fails here when its migration connection was closed.
	_, _ = io.WriteString(first.release, "\n")
	first.wait(t, "first")
	if second.wait(t, "second") {
		t.Error("second helper migrated the template again")
	}

	// A later process with the same admin URL reuses the template.
	if startTemplateHelper(ctx, t, s.admins[0], s.key, false).wait(t, "third") {
		t.Error("third helper migrated the template again")
	}
}

// TestPostgresTemplateRebuildsUnfinishedTemplate proves that a template
// without the ready comment and without a builder is replaced.
func TestPostgresTemplateRebuildsUnfinishedTemplate(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), setupTimeout)
	defer cancel()
	s := newTemplateServer(ctx, t)
	if _, err := s.observer.Exec(ctx, "CREATE DATABASE "+s.template); err != nil {
		t.Fatal("create unfinished template failed")
	}

	if !startTemplateHelper(ctx, t, s.admins[1], s.key, false).wait(t, "rebuilding") {
		t.Error("helper did not migrate the unfinished template")
	}
	ready, err := templateIsReady(ctx, s.observer, s.template)
	if err != nil || !ready {
		t.Fatalf("template is not ready after the rebuild: ready=%t error=%v", ready, err)
	}
}
