// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/internal/atomicfile"
)

type setupAction string

const (
	setupSet    setupAction = "set"
	setupRemove setupAction = "remove"
	// setupRestore brings back the value from before setup.
	setupRestore setupAction = "restore"
	// setupKeep marks a setting that somebody changed after setup.
	setupKeep setupAction = "keep"
)

// setupChange never carries the previous value, which can be a credential.
type setupChange struct {
	Setting string
	Action  setupAction
	Value   string `json:",omitempty"`
}

type setupResult struct {
	Client          setupClient
	Config          string
	URL, Model      string        `json:",omitempty"`
	Workspace       string        `json:",omitempty"`
	KeyFile, Backup string        `json:",omitempty"`
	KeyID           string        `json:",omitempty"`
	DryRun, Undone  bool          `json:",omitempty"`
	Changes         []setupChange `json:",omitempty"`
	Notes           []string      `json:",omitempty"`
}

// setupState records how to undo the changes of one client.
type setupState struct {
	Config, URL, KeyID string
	Workspace          string `json:",omitempty"`
	// Created is set when the configuration file did not exist.
	Created bool
	// Exact is set while Backup differs from the file only by our changes.
	Exact bool
	// Written is the SHA-256 digest of the file that setup wrote last.
	Written string
	Edits   []setupRecord
	// Objects lists the parents that setup created.
	Objects [][]string
}

type setupRecord struct {
	Path            []string
	Previous, Value *string
}

type setupOptions struct {
	client                          setupClient
	model                           string
	context                         int
	cloud, issueKey, dryRun, revert bool
}

func setupOption(arg string) bool {
	return slices.Contains([]string{"--model", "--context", "--cloud", "--issue-key", "--dry-run", "--undo"}, arg)
}

func parseSetup(args []string) (setupOptions, error) {
	var o setupOptions
	usage := errors.New("use setup claude-code|codex|opencode --model ALIAS [--context TOKENS] [--cloud] [--issue-key] [--dry-run], or setup CLIENT --undo")
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "--cloud":
			o.cloud = true
		case "--issue-key":
			o.issueKey = true
		case "--dry-run":
			o.dryRun = true
		case "--undo":
			o.revert = true
		case "--model", "--context":
			if len(args) == 0 || args[0] == "" || setupOption(args[0]) {
				return o, errors.New("missing option value")
			}
			value := args[0]
			args = args[1:]
			if arg == "--model" {
				if !utf8.ValidString(value) || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
					return o, errors.New("--model must be a gateway alias without spaces")
				}
				o.model = value
				continue
			}
			tokens, err := strconv.Atoi(value)
			if err != nil || tokens < 1 {
				return o, errors.New("--context must be a positive number of tokens")
			}
			o.context = tokens
		default:
			if o.client != "" {
				return o, usage
			}
			o.client = setupClient(arg)
		}
	}
	if _, ok := setupClients[o.client]; !ok {
		return o, usage
	}
	if o.revert == (o.model != "") || o.revert && (o.context > 0 || o.cloud || o.issueKey) {
		return o, usage
	}
	return o, nil
}

// setupServer returns the address of the gateway. Only --issue-key uses the
// server of a saved login, because a supplied key can belong to another one.
func (o options) setupServer(ctx context.Context, args setupOptions) (string, error) {
	base := o.flags.URL
	if base == "" && args.cloud {
		base = login.CloudURL
	}
	if base == "" {
		base = os.Getenv("DELINO_GATEWAY_URL")
	}
	if base == "" && args.issueKey {
		return login.DefaultInstallationURL(ctx)
	}
	if base == "" {
		base = login.DefaultURL
	}
	return login.BaseURL(base)
}

// setupFiles are private to this command. The directory ignores itself in Git
// because people keep configuration directories in repositories.
type setupFiles struct{ directory, key, state, backup string }

func newSetupFiles(client setupClient) (setupFiles, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return setupFiles{}, errors.New("could not find the user configuration directory")
	}
	dir = filepath.Join(dir, "delino-gateway", "setup")
	name := filepath.Join(dir, string(client))
	return setupFiles{dir, name + ".key", name + ".json", name + ".backup"}, nil
}

// keyUsed reports whether a setting mentions the key file. It compares only the
// end of the path, because people also write the start as ~ or a variable.
func (f setupFiles) keyUsed(setting any) bool {
	switch v := setting.(type) {
	case string:
		return strings.Contains(v, filepath.Join("delino-gateway", "setup", filepath.Base(f.key)))
	case []any:
		return slices.ContainsFunc(v, f.keyUsed)
	case map[string]any:
		for _, value := range v {
			if f.keyUsed(value) {
				return true
			}
		}
	}
	return false
}

func (f setupFiles) load() (*setupState, error) {
	data, err := os.ReadFile(f.state)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var state setupState
	if err != nil || json.Unmarshal(data, &state) != nil || state.Config == "" {
		return nil, errors.New("could not read the setup record " + f.state)
	}
	// Keep a link that replaced the file or its directory after setup, for
	// example when somebody moved the file to a dotfiles checkout.
	if target, err := filepath.EvalSymlinks(state.Config); err == nil {
		state.Config = target
	}
	return &state, nil
}

// ignoreSelf creates the directory and makes Git ignore it.
func (f setupFiles) ignoreSelf() error {
	if err := os.MkdirAll(f.directory, 0o700); err != nil {
		return err
	}
	return replaceFile(filepath.Join(f.directory, ".gitignore"), []byte("*\n"), 0o600)
}

func (f setupFiles) withLock(change func() error) error {
	locked := false
	err := (credstore.Store{Dir: f.directory}).WithLock(func() error {
		locked = true
		// Git must ignore the persistent lock file even if the change fails.
		if _, err := os.Lstat(filepath.Join(f.directory, ".gitignore")); errors.Is(err, fs.ErrNotExist) {
			if err := f.ignoreSelf(); err != nil {
				return fmt.Errorf("could not ignore the setup directory %s: %w", f.directory, err)
			}
		}
		return change()
	})
	if err != nil && !locked {
		return fmt.Errorf("could not lock the setup directory %s: %w", f.directory, err)
	}
	return err
}

func (f setupFiles) store(name string, data []byte) error {
	if err := f.ignoreSelf(); err != nil {
		return err
	}
	return replaceFile(name, data, 0o600)
}

// snapshot reads the private files and returns a function that brings them back.
func (f setupFiles) snapshot() (func() error, error) {
	names := []string{f.key, f.state, f.backup}
	previous := make([][]byte, len(names))
	for i, name := range names {
		data, err := os.ReadFile(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("could not read " + name)
		}
		previous[i] = data
	}
	return func() error {
		var failed error
		for i, name := range names {
			// A file that did not change needs no write, which can fail again.
			data, err := os.ReadFile(name)
			if err == nil && previous[i] != nil && bytes.Equal(data, previous[i]) {
				continue
			}
			if previous[i] != nil {
				err = f.store(name, previous[i])
			} else if err = os.Remove(name); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			failed = errors.Join(failed, err)
		}
		return failed
	}, nil
}

// replaceFile writes a complete file or changes nothing.
func replaceFile(path string, data []byte, mode fs.FileMode) error {
	return atomicfile.WriteFile(path, data, atomicfile.Options{Perm: mode, Sync: true})
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func lookup(tree map[string]any, path []string) (any, bool) {
	var value any = tree
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		if value, ok = object[key]; !ok {
			return nil, false
		}
	}
	return value, true
}

// assign changes tree in place. A nil value removes the setting.
func assign(tree map[string]any, path []string, value any, remove bool) {
	for _, key := range path[:len(path)-1] {
		child, ok := tree[key].(map[string]any)
		if !ok {
			if remove {
				return
			}
			child = map[string]any{}
			tree[key] = child
		}
		tree = child
	}
	if remove {
		delete(tree, path[len(path)-1])
		return
	}
	tree[path[len(path)-1]] = value
}

// editor applies edits to the text and to its decoded form. finish compares
// both, so that a wrong text edit never reaches the disk.
type editor struct {
	format configFormat
	data   []byte
	want   map[string]any
}

func newEditor(format configFormat, data []byte) (*editor, error) {
	want, err := format.decode(data)
	return &editor{format, data, want}, err
}

// equalConfigValues keeps the decoded TOML tree comparison strict while
// treating two NaN values as equal. Other configuration formats retain their
// existing reflect.DeepEqual behavior.
func equalConfigValues(format configFormat, a, b any) bool {
	if _, ok := format.(tomlConfig); ok {
		return equalTOMLValues(a, b)
	}
	return reflect.DeepEqual(a, b)
}

func equalTOMLValues(a, b any) bool {
	switch av := a.(type) {
	case float64:
		bv, ok := b.(float64)
		return ok && (av == bv || math.IsNaN(av) && math.IsNaN(bv))
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || (av == nil) != (bv == nil) || len(av) != len(bv) {
			return false
		}
		for key, value := range av {
			other, ok := bv[key]
			if !ok || !equalTOMLValues(value, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || (av == nil) != (bv == nil) || len(av) != len(bv) {
			return false
		}
		for i, value := range av {
			if !equalTOMLValues(value, bv[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

func (e *editor) equal(path []string, raw string, other *string) bool {
	if other == nil {
		return false
	}
	a, err := e.format.decodeRaw(path, raw)
	b, err2 := e.format.decodeRaw(path, *other)
	return err == nil && err2 == nil && reflect.DeepEqual(a, b)
}

func (e *editor) apply(path []string, raw *string) error {
	var err error
	if raw == nil {
		assign(e.want, path, nil, true)
		e.data, err = e.format.remove(e.data, path)
		return err
	}
	value, err := e.format.decodeRaw(path, *raw)
	if err != nil {
		return err
	}
	assign(e.want, path, value, false)
	e.data, err = e.format.set(e.data, path, *raw)
	return err
}

func (e *editor) finish() error {
	got, err := e.format.decode(e.data)
	if err != nil || !equalConfigValues(e.format, got, e.want) {
		return errors.New("could not edit the file without changing other settings. Nothing was written")
	}
	return nil
}

// revert restores one setting. It reports false when the current value is not
// the value that setup wrote, also when it now has a form that the command
// cannot edit.
func (e *editor) revert(record setupRecord) (bool, error) {
	if !e.has(record.Path, record.Value) {
		return false, nil
	}
	return true, e.apply(record.Path, record.Previous)
}

// has reports whether the setting has this value. A nil value is a missing
// setting.
func (e *editor) has(path []string, value *string) bool {
	raw, exists, err := e.format.get(e.data, path)
	return err == nil && exists == (value != nil) && (!exists || e.equal(path, raw, value))
}

func (o options) setup(ctx context.Context, in io.Reader, out io.Writer) error {
	args, err := parseSetup(o.args[1:])
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// The clients read the key with cat, and the private files rely on
		// permission bits.
		return errors.New("setup supports Linux and macOS")
	}
	spec := setupClients[args.client]
	files, err := newSetupFiles(args.client)
	if err != nil {
		return err
	}
	var result setupResult
	if args.revert {
		result, err = undoSetup(spec, files, args.dryRun)
	} else {
		result, err = o.runSetup(ctx, in, spec, files, args, login.Resolve)
	}
	if err != nil {
		return err
	}
	result.Client, result.DryRun = args.client, args.dryRun
	if o.json {
		return json.NewEncoder(out).Encode(result)
	}
	_, err = io.WriteString(out, result.text(spec.title))
	return err
}

type loginResolver func(context.Context, login.Request) (login.Connection, error)

func (o options) runSetup(ctx context.Context, in io.Reader, spec clientSpec, files setupFiles, args setupOptions, resolve loginResolver) (setupResult, error) {
	var result setupResult
	base, err := o.setupServer(ctx, args)
	if err != nil {
		return result, err
	}
	config, err := spec.config()
	if err != nil {
		return result, err
	}
	result = setupResult{Config: config, URL: base, Model: args.model, KeyFile: files.key}
	wanted := spec.edits(setupTarget{base, args.model, files.key, args.context})
	plan, err := planConfig(spec, files, "setup "+string(args.client), config, base, wanted)
	if err != nil {
		return result, err
	}
	state, edit := plan.state, plan.edit
	result.Changes = plan.changes

	for _, name := range spec.competing {
		if os.Getenv(name) != "" {
			result.Notes = append(result.Notes, name+" is set in this shell and takes precedence over the configuration. Unset it before you start "+spec.title+".")
		}
	}
	result.Notes = append(result.Notes, "The alias "+args.model+" needs a route that permits POST "+spec.operation+" with streaming, tools and reasoning.")

	// Reuse a stored key only for the gateway that it belongs to.
	stored := state != nil && state.URL == base
	if _, err := os.Lstat(files.key); err == nil && !stored {
		others, err := spec.format.decode(edit.data)
		if err != nil {
			return result, err
		}
		for _, w := range wanted {
			assign(others, w.path, nil, true)
		}
		if files.keyUsed(others) {
			return result, fmt.Errorf("another setting in %s reads %s and may use a different gateway. Remove that setting or the key file first", config, files.key)
		}
	}
	var previous *setupState
	if stored {
		if _, err := os.Stat(files.key); err == nil {
			previous = state
		}
	}
	workspace := o.flags.Workspace
	if workspace == "" && !args.cloud {
		workspace = os.Getenv("DELINO_GATEWAY_WORKSPACE")
	}
	key, err := setupKey(ctx, in, args, base, workspace, previous, resolve)
	if err != nil {
		return result, err
	}
	plan.next.KeyID, result.KeyID = key.id, key.id
	plan.next.Workspace, result.Workspace = key.workspace, key.workspace
	if args.dryRun {
		return result, nil
	}
	if key.value == "" {
		result.Notes = append(result.Notes, "The stored virtual key stays in use.")
	}
	if result.Backup, err = plan.commit(key.value); err != nil {
		if args.issueKey && key.value != "" {
			err = errors.New(err.Error() + ". The gateway already issued the key " + key.id + ", which is not in use. Revoke it with rpc key.revoke")
		}
		return result, err
	}
	if key.value != "" && state != nil && state.KeyID != "" {
		result.Notes = append(result.Notes, "The gateway at "+state.URL+" still accepts the previous key "+state.KeyID+", which is not in use now. Revoke it with rpc key.revoke.")
	}
	return result, nil
}

// configPlan is a checked change of one client configuration. Nothing is on the
// disk before commit.
type configPlan struct {
	files    setupFiles
	config   string
	original []byte
	mode     fs.FileMode
	state    *setupState // The record of an earlier change, or nil.
	next     setupState
	edit     *editor
	changes  []setupChange
}

// planConfig computes the edits that give the wanted settings. A setting that
// an earlier change made and that is not wanted now gets its previous value.
// command is what the user can run to undo the change.
func planConfig(spec clientSpec, files setupFiles, command, config, base string, wanted []setupEdit) (*configPlan, error) {
	state, err := files.load()
	if err != nil {
		return nil, err
	}
	if state != nil && state.Config != config {
		return nil, fmt.Errorf("setup already changed %s. Run %s --undo first", state.Config, command)
	}
	original, mode, err := readConfig(config)
	if err != nil {
		return nil, err
	}
	next := setupState{Config: config, URL: base, Created: original == nil, Exact: true}
	var records []setupRecord
	if state != nil {
		next.KeyID = state.KeyID
	}
	// The previous values of a deleted file do not belong into a new one.
	if state != nil && original != nil {
		next.Created, next.Objects, records = state.Created, state.Objects, state.Edits
		next.Exact = state.Exact && digest(original) == state.Written
	}
	edit, err := newEditor(spec.format, original)
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", config, err)
	}
	p := &configPlan{files: files, config: config, original: original, mode: mode, state: state, edit: edit}
	for _, record := range records {
		if !slices.ContainsFunc(wanted, func(w setupEdit) bool { return slices.Equal(w.path, record.Path) }) {
			change := setupChange{Setting: strings.Join(record.Path, "."), Action: setupRestore}
			if record.Previous == nil {
				change.Action = setupRemove
			}
			before := edit.data
			if _, err := edit.revert(record); err != nil {
				return nil, err
			}
			if !bytes.Equal(before, edit.data) {
				p.changes = append(p.changes, change)
			}
		}
	}
	for _, w := range wanted {
		raw, exists, err := edit.format.get(edit.data, w.path)
		if err != nil {
			return nil, fmt.Errorf("could not edit %s: %w", config, err)
		}
		record := setupRecord{Path: w.path, Value: w.value}
		if exists {
			record.Previous = &raw
		}
		ours := false
		if i := slices.IndexFunc(records, func(r setupRecord) bool { return slices.Equal(r.Path, w.path) }); i >= 0 {
			old := records[i]
			if ours = edit.has(w.path, old.Value); ours {
				record.Previous = old.Previous
			}
		}
		if _, table := edit.format.(tomlConfig); table && len(w.path) > 1 && exists && !ours {
			return nil, fmt.Errorf("%s already defines %s. Remove or rename that table first", config, strings.Join(w.path, "."))
		}
		next.Edits = append(next.Edits, record)
		if edit.has(w.path, w.value) {
			continue
		}
		for i := 1; i < len(w.path) && w.value != nil; i++ {
			if _, found := lookup(edit.want, w.path[:i]); !found {
				next.Objects = append(next.Objects, w.path[:i])
			}
		}
		if err := edit.apply(w.path, w.value); err != nil {
			return nil, fmt.Errorf("could not edit %s: %w", config, err)
		}
		change := setupChange{Setting: strings.Join(w.path, "."), Action: setupRemove}
		if w.value != nil {
			change.Action, change.Value = setupSet, *w.value
		}
		p.changes = append(p.changes, change)
	}
	p.next = next
	return p, edit.finish()
}

func (p *configPlan) commit(key string) (backup string, err error) {
	err = p.files.withLock(func() error {
		backup, err = p.commitLocked(key)
		return err
	})
	return backup, err
}

// commitLocked checks the plan and writes the backup, the undo record, the
// optional key and then the configuration. The caller holds the lock until
// the write or rollback finishes.
func (p *configPlan) commitLocked(key string) (string, error) {
	files := p.files
	// The configuration did not change, so it still needs the previous key,
	// and only the previous record can undo it.
	var rollback func() error
	fail := func(message string) error {
		if rollback != nil && rollback() != nil {
			message += ". Could not restore the previous files in " + files.directory
		}
		return errors.New(message)
	}
	// Another setup can have finished while the gateway issued the key. Its
	// private files belong to the configuration that is now active.
	if err := checkConfig(p.config, p.original); err != nil {
		return "", fail(err.Error())
	}
	if latest, err := files.load(); err != nil || !reflect.DeepEqual(latest, p.state) {
		return "", fail(files.state + " changed during setup. Run the command again")
	}
	var err error
	if rollback, err = files.snapshot(); err != nil {
		return "", fail(err.Error())
	}
	backup := ""
	if !p.next.Created {
		backup = files.backup
		if p.state == nil {
			if err := files.store(files.backup, p.original); err != nil {
				return "", fail("could not write the backup")
			}
		}
	}
	// Write the record and the key before the configuration that needs them.
	p.next.Written = digest(p.edit.data)
	record, err := json.MarshalIndent(p.next, "", "  ")
	if err != nil || files.store(files.state, record) != nil {
		return "", fail("could not write the setup record")
	}
	if key != "" {
		if err := files.store(files.key, []byte(key+"\n")); err != nil {
			return "", fail("could not write the key file")
		}
	}
	if err := replaceConfig(p.config, p.original, p.edit.data, p.mode); err != nil {
		return "", fail(err.Error())
	}
	return backup, nil
}

// readConfig returns nil data for a missing file.
func readConfig(path string) ([]byte, fs.FileMode, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, nil
	}
	if err == nil && (!info.Mode().IsRegular() || info.Size() > 16<<20) {
		err = errors.New("not a regular file")
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, 0, errors.New("could not read " + path)
	}
	return append([]byte{}, data...), info.Mode().Perm(), nil
}

func checkConfig(path string, original []byte) error {
	current, _, err := readConfig(path)
	if err != nil {
		return err
	}
	if (current == nil) != (original == nil) || !bytes.Equal(current, original) {
		return errors.New(path + " changed during setup. Run the command again")
	}
	return nil
}

// replaceConfig refuses to discard a change that the client made meanwhile. It
// removes the file when data is nil.
func replaceConfig(path string, original, data []byte, mode fs.FileMode) error {
	if err := checkConfig(path, original); err != nil {
		return err
	}
	if data == nil {
		if os.Remove(path) != nil {
			return errors.New("could not remove " + path)
		}
		return nil
	}
	if original != nil && bytes.Equal(original, data) {
		return nil
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil || replaceFile(path, data, mode) != nil {
		return errors.New("could not write " + path)
	}
	return nil
}

type setupCredential struct {
	value, id, workspace string
}

// setupKey leaves the value empty when the stored key stays in use.
func setupKey(ctx context.Context, in io.Reader, args setupOptions, base, workspace string, stored *setupState, resolve loginResolver) (setupCredential, error) {
	reuse := func() (setupCredential, error) {
		if stored.KeyID != "" && strings.TrimSpace(stored.Workspace) == "" {
			return setupCredential{}, fmt.Errorf("the stored key has no recorded workspace. Run delino-gateway setup %s --undo and revoke the stored key with rpc key.revoke before issuing another key", args.client)
		}
		if args.issueKey && workspace != "" && workspace != stored.Workspace {
			return setupCredential{}, fmt.Errorf("the stored key belongs to workspace %q. You requested workspace %q. Run delino-gateway setup %s --undo and revoke the stored key with rpc key.revoke before issuing another key", stored.Workspace, workspace, args.client)
		}
		return setupCredential{id: stored.KeyID, workspace: stored.Workspace}, nil
	}
	if args.issueKey {
		if stored != nil && stored.KeyID != "" {
			return reuse()
		}
		// The address selects the token, so that no other gateway gets it.
		request := login.Request{Kind: login.Installation, URL: base, Workspace: workspace}
		if args.cloud {
			request.Kind = login.Cloud
		}
		connection, err := resolve(ctx, request)
		if err != nil {
			return setupCredential{}, err
		}
		if connection.Token == "" {
			if args.cloud {
				return setupCredential{}, errors.New("--issue-key needs a Cloud login for " + base + ". Run cloud login --save or set DELINO_GATEWAY_CLOUD_TOKEN")
			}
			return setupCredential{}, errors.New("--issue-key needs a login for " + base + ". Run login EMAIL --save or set DELINO_GATEWAY_TOKEN")
		}
		if args.dryRun {
			return setupCredential{}, nil
		}
		return issueSetupKey(ctx, args.client, connection)
	}
	key := os.Getenv("DELINO_GATEWAY_KEY")
	if key == "" && !args.dryRun {
		if f, ok := in.(*os.File); !ok || !terminal(f) {
			data, err := io.ReadAll(io.LimitReader(in, 4097))
			if err != nil || len(data) > 4096 {
				return setupCredential{}, errors.New("could not read one key of up to 4096 bytes")
			}
			key = strings.TrimSpace(string(data))
		}
	}
	if key == "" {
		if stored != nil {
			return reuse()
		}
		if args.dryRun {
			return setupCredential{}, nil
		}
		return setupCredential{}, errors.New("supply a virtual key in DELINO_GATEWAY_KEY or on standard input, or use --issue-key")
	}
	// A management credential in a client would give it far more access.
	if !strings.HasPrefix(key, "dgv_") && !strings.HasPrefix(key, "dge_") || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return setupCredential{}, errors.New("the key is not a gateway virtual key")
	}
	return setupCredential{value: key}, nil
}

func issueSetupKey(ctx context.Context, client setupClient, connection login.Connection) (setupCredential, error) {
	request := options{url: connection.URL, workspace: connection.Workspace, flags: login.Request{Kind: connection.Kind}}
	call := func(action string, input any, result any) error {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		_, raw, err := request.call(ctx, action, data, connection.Token)
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, result) != nil {
			return errors.New("the gateway returned an unexpected result for " + action)
		}
		return nil
	}
	if request.workspace == "" {
		workspace, err := onlyWorkspace(ctx, connection)
		if err != nil {
			return setupCredential{}, err
		}
		request.workspace = workspace
	}
	name := string(client)
	if host, err := os.Hostname(); err == nil && host != "" {
		name += " on " + host
	}
	var issued struct{ KeyID, Token string }
	err := call("key.issue", map[string]string{"Name": name}, &issued)
	var failed *rpcFailure
	if errors.As(err, &failed) && (&connect.Problem{Code: failed.code}).Refused() {
		return setupCredential{}, err // The gateway issued nothing.
	}
	if err == nil && (issued.Token == "" || issued.KeyID == "") {
		err = errors.New("the gateway returned an unexpected result for key.issue")
	}
	if err != nil {
		// The name is not unique, so only the person can select the key.
		return setupCredential{}, fmt.Errorf("%w. The gateway may have issued a virtual key with the name %q and without an expiry, which nothing uses. Before you run the command again, look for a new key with this name in the result of rpc key.list, and revoke it with rpc key.revoke", err, name)
	}
	return setupCredential{value: issued.Token, id: issued.KeyID, workspace: request.workspace}, nil
}

func undoSetup(spec clientSpec, files setupFiles, dryRun bool) (result setupResult, err error) {
	if dryRun {
		return restoreSetup(spec, files, true)
	}
	err = files.withLock(func() error {
		result, err = restoreSetup(spec, files, false)
		return err
	})
	return result, err
}

// restoreSetup reads the undo record and restores the previous settings. The
// caller holds the lock for an undo that writes files.
func restoreSetup(spec clientSpec, files setupFiles, dryRun bool) (setupResult, error) {
	var result setupResult
	state, err := files.load()
	if err != nil {
		return result, err
	}
	if state == nil {
		return result, errors.New("setup has not changed " + spec.title + " for this user")
	}
	result = setupResult{Config: state.Config, KeyID: state.KeyID, Workspace: state.Workspace, Undone: !dryRun}
	current, mode, err := readConfig(state.Config)
	if err != nil {
		return result, err
	}
	kept, keyUsed := false, false
	if current != nil {
		edit, err := newEditor(spec.format, current)
		if err != nil {
			return result, fmt.Errorf("could not read %s: %w", state.Config, err)
		}
		for _, record := range slices.Backward(state.Edits) {
			change := setupChange{Setting: strings.Join(record.Path, "."), Action: setupRestore}
			if record.Previous == nil {
				change.Action = setupRemove
			}
			if record.Previous == nil && record.Value == nil || record.Value != nil && record.Previous != nil && edit.equal(record.Path, *record.Previous, record.Value) {
				// setup found the setting as it wanted it.
				continue
			}
			if edit.has(record.Path, record.Previous) {
				// An interrupted undo or the user already restored it.
				continue
			}
			restored, err := edit.revert(record)
			if err != nil {
				return result, fmt.Errorf("could not edit %s: %w", state.Config, err)
			}
			if !restored {
				change.Action, kept = setupKeep, true
			}
			result.Changes = append(result.Changes, change)
		}
		for _, path := range slices.Backward(state.Objects) {
			if value, ok := lookup(edit.want, path); ok && reflect.DeepEqual(value, map[string]any{}) {
				if _, table := spec.format.(tomlConfig); table {
					assign(edit.want, path, nil, true)
				} else if err := edit.apply(path, nil); err != nil {
					return result, err
				}
			}
		}
		if err := edit.finish(); err != nil {
			return result, err
		}
		// An empty file stays. Only nil removes it.
		restored := append([]byte{}, edit.data...)
		if state.Exact && !state.Created && digest(current) == state.Written {
			// The backup also has the previous formatting. The settings do
			// not depend on it.
			if backup, err := os.ReadFile(files.backup); err == nil {
				if settings, err := spec.format.decode(backup); err == nil && equalConfigValues(spec.format, settings, edit.want) {
					restored = backup
				}
			}
		}
		settings, err := spec.format.decode(restored)
		if err != nil {
			return result, fmt.Errorf("could not read the restored settings: %w", err)
		}
		keyUsed = files.keyUsed(settings)
		if !dryRun {
			// Keep a comment that somebody added to the new file.
			if text := strings.Join(strings.Fields(string(restored)), ""); state.Created && (text == "" || text == "{}") {
				restored = nil
			}
			if err := replaceConfig(state.Config, current, restored, mode); err != nil {
				return result, err
			}
		}
	} else if !state.Created {
		kept = true
		result.Notes = append(result.Notes, state.Config+" no longer exists. Setup did not restore it.")
	}
	if kept && current != nil {
		result.Notes = append(result.Notes, "Settings that changed after setup were kept.")
	}
	if keyUsed {
		result.KeyFile = files.key
		result.Notes = append(result.Notes, "The configuration still reads the key file, so the file was kept. Delete it when no setting uses it.")
	}
	if state.KeyID != "" {
		result.Notes = append(result.Notes, "The gateway still accepts the key "+state.KeyID+". Revoke it with rpc key.revoke.")
	}
	if dryRun {
		return result, nil
	}
	var remove []string
	if !keyUsed {
		remove = append(remove, files.key)
	}
	if kept && !state.Created {
		result.Backup = files.backup
	} else {
		remove = append(remove, files.backup)
	}
	// Remove the record last, so that a repeated undo can finish the work.
	for _, path := range append(remove, files.state) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return result, errors.New("could not remove " + path)
		}
	}
	return result, nil
}

func (r setupResult) text(title string) string {
	var b strings.Builder
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", name, escaped(value))
		}
	}
	line("Client", title)
	line("Configuration", r.Config)
	line("Gateway", r.URL)
	line("Workspace", r.Workspace)
	line("Model", r.Model)
	if r.KeyFile != "" {
		line("Virtual key", "******** in "+r.KeyFile+" (only you can read it)")
	}
	line("Key ID", r.KeyID)
	line("Backup", r.Backup)
	b.WriteString("Changes:\n")
	if len(r.Changes) == 0 {
		b.WriteString("  none\n")
	}
	for _, change := range r.Changes {
		fmt.Fprintf(&b, "  %s %s", change.Action, change.Setting)
		if change.Value != "" {
			var pretty bytes.Buffer
			if strings.HasPrefix(change.Value, "{") && json.Indent(&pretty, []byte(change.Value), "  ", "  ") == nil {
				change.Value = pretty.String()
			}
			if strings.HasPrefix(change.Value, "[") {
				b.WriteString("\n    " + strings.ReplaceAll(change.Value, "\n", "\n    "))
			} else {
				b.WriteString(" = " + change.Value)
			}
		}
		b.WriteString("\n")
	}
	for _, note := range r.Notes {
		b.WriteString("Note: " + escaped(note) + "\n")
	}
	switch {
	case r.DryRun:
		b.WriteString("Dry run. No file was written and no key was issued.\n")
	case r.Undone:
		b.WriteString("The settings from before setup are active again.\n")
	default:
		b.WriteString("Restart running sessions. Run delino-gateway setup " + string(r.Client) + " --undo to restore the previous settings.\n")
	}
	return b.String()
}
