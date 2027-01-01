// SPDX-License-Identifier: Apache-2.0

//go:build darwin || linux

package operator

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

func TestSetupDirectoryLock(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "delino-gateway", "setup")
	files := setupFiles{dir, filepath.Join(dir, "claude-code.key"), filepath.Join(dir, "claude-code.json"), filepath.Join(dir, "claude-code.backup")}
	config := filepath.Join(root, "settings.json")
	const original = "{}\n"
	const gateway = "https://gateway.example"
	setupWrite(t, config, original)
	spec := setupClients[clientClaudeCode]

	type commitResult struct {
		key, backup string
		plan        *configPlan
		err         error
	}
	plans := make(map[string]*configPlan, 2)
	for _, model := range []string{"first", "second"} {
		wanted := spec.edits(setupTarget{url: gateway, model: model, keyFile: files.key})
		plan, err := planConfig(spec, files, "setup claude-code", config, gateway, wanted)
		if err != nil {
			t.Fatal(err)
		}
		plans["dgv_"+model] = plan
	}
	committed := make(chan commitResult, len(plans))
	started := make(chan struct{}, len(plans))
	release := holdSetupDirectoryLock(t, dir)
	for key, plan := range plans {
		go func() {
			started <- struct{}{}
			backup, err := plan.commit(key)
			committed <- commitResult{key, backup, plan, err}
		}()
	}
	<-started
	<-started
	var results []commitResult
	select {
	case result := <-committed:
		t.Error("a setup commit completed while another process held the lock")
		results = append(results, result)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	for len(results) < 2 {
		select {
		case result := <-committed:
			results = append(results, result)
		case <-time.After(10 * time.Second):
			t.Fatal("setup commit did not finish after the lock was released")
		}
	}
	winner, loser := results[0], results[1]
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || loser.err == nil || !strings.Contains(loser.err.Error(), "changed during setup") {
		t.Fatalf("expected one commit and one stale plan error, got %v and %v", winner.err, loser.err)
	}
	if winner.backup != files.backup || setupRead(t, files.backup) != original {
		t.Fatal("the first backup was not preserved")
	}
	if !files.keyUsed(winner.plan.edit.want) || setupRead(t, config) != string(winner.plan.edit.data) ||
		setupRead(t, files.key) != winner.key+"\n" {
		t.Fatal("the configuration and key do not match the successful plan")
	}
	record, err := files.load()
	if err != nil || record == nil || record.Written != digest(winner.plan.edit.data) {
		t.Fatalf("the undo record does not match the successful plan: %v", err)
	}

	release = holdSetupDirectoryLock(t, dir)
	undone := make(chan error, 1)
	go func() {
		started <- struct{}{}
		_, err := undoSetup(spec, files, false)
		undone <- err
	}()
	<-started
	select {
	case err := <-undone:
		t.Fatalf("undo completed while another process held the lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-undone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("undo did not finish after the lock was released")
	}
	if setupRead(t, config) != original {
		t.Fatal("undo did not restore the original configuration")
	}
	for _, name := range []string{files.key, files.state, files.backup} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("undo left %s: %v", name, err)
		}
	}
}

const setupLockHelperDir = "DELINO_GATEWAY_TEST_SETUP_LOCK_DIR"

// TestSetupLockHolder holds the lock in a helper process until the parent closes
// the input pipe.
func TestSetupLockHolder(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(setupLockHelperDir)
	if dir == "" {
		t.Skip("helper process only")
	}
	err := (credstore.Store{Dir: dir}).WithLock(func() error {
		fmt.Println("locked")
		_, err := io.Copy(io.Discard, os.Stdin)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func holdSetupDirectoryLock(t *testing.T, dir string) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSetupLockHolder$")
	cmd.Env = append(cmd.Environ(), setupLockHelperDir+"="+dir)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wait := true
	finish := func() error {
		if !wait {
			return nil
		}
		wait = false
		_ = stdin.Close()
		return cmd.Wait()
	}
	t.Cleanup(func() { _ = finish() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("setup lock helper did not acquire the lock: %q, %v", line, err)
	}
	return func() {
		t.Helper()
		if err := finish(); err != nil {
			t.Fatal(err)
		}
	}
}
