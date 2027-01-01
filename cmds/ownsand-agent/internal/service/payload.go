// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Payloads holds the Windows service's retained executables and the working
// executable that the agent updates. The service launcher lives outside them.
type Payloads struct {
	Dir   string
	Write func(path string, data []byte, mode fs.FileMode) error
}

type Payload struct {
	Path     string
	Digest   string
	previous string
}

const payloadSelection = "selected"

type payloadSelectionRecord struct {
	Current  string `json:"current"`
	Previous string `json:"previous,omitempty"`
}

// Initialize retains the trusted executable supplied by the operator before
// the installer registers the launcher with the service control manager.
func (p Payloads) Initialize(data []byte) error {
	_, err := p.selectPayload(data, "")
	return err
}

func (p Payloads) retained(digest string) string {
	return filepath.Join(p.Dir, "payload-"+digest+".exe")
}

func (p Payloads) working(digest string) string {
	return filepath.Join(p.Dir, "run-"+digest+".exe")
}

func (p Payloads) selectPayload(data []byte, previous string) (Payload, error) {
	digest := digestBytes(data)
	path := p.working(digest)
	if err := p.Write(p.retained(digest), data, 0o700); err != nil {
		return Payload{}, fmt.Errorf("retain the service payload: %w", err)
	}
	if err := p.Write(path, data, 0o700); err != nil {
		return Payload{}, fmt.Errorf("prepare the service payload: %w", err)
	}
	record, err := json.Marshal(payloadSelectionRecord{Current: digest, Previous: previous})
	if err != nil {
		return Payload{}, err
	}
	if err := p.Write(filepath.Join(p.Dir, payloadSelection), record, 0o600); err != nil {
		return Payload{}, fmt.Errorf("select the service payload: %w", err)
	}
	return Payload{Path: path, Digest: digest, previous: previous}, nil
}

// Recover selects the version for this start. The updater publishes verified
// bytes with its final rename onto Path. If it stops between renames, Path is
// absent and the launcher restores it from an independent retained copy.
func (p Payloads) Recover() (Payload, error) {
	return p.recover(func(string, error) {})
}

func (p Payloads) recover(warn func(message string, err error)) (Payload, error) {
	raw, err := os.ReadFile(filepath.Join(p.Dir, payloadSelection))
	if err != nil {
		return Payload{}, fmt.Errorf("read the service payload selection: %w", err)
	}
	var selection payloadSelectionRecord
	if err := json.Unmarshal(raw, &selection); err != nil {
		return Payload{}, fmt.Errorf("decode the service payload selection: %w", err)
	}
	digest := selection.Current
	if !validPayloadDigest(digest) || (selection.Previous != "" && !validPayloadDigest(selection.Previous)) {
		return Payload{}, errors.New("invalid service payload selection")
	}
	path := p.working(digest)
	running := Payload{Path: path, Digest: digest, previous: selection.Previous}
	changed, err := running.published()
	if err == nil && !changed {
		return running, nil
	}
	if err == nil {
		// The previous payload stays available even if the launcher is
		// interrupted while retaining and selecting the new executable.
		data, err := os.ReadFile(path)
		if err != nil {
			return Payload{}, err
		}
		return p.selectPayload(data, digest)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Payload{}, err
	}
	data, err := os.ReadFile(p.retained(digest))
	if err != nil {
		return Payload{}, fmt.Errorf("read the retained service payload: %w", err)
	}
	if digestBytes(data) != digest {
		return Payload{}, errors.New("retained service payload does not match its selection")
	}
	if err := p.restore(path, data, warn); err != nil {
		return Payload{}, fmt.Errorf("restore the retained service payload: %w", err)
	}
	return running, nil
}

// restore writes the verified retained bytes to the absent working executable.
// The updater keeps path+".new" when its rollback fails, and on a full volume
// that file can occupy the space that this write needs. The launcher never
// reads it, so after a failed write restore removes it and writes once more.
// No age guard applies: the launcher has not started a payload yet, and the
// restart that follows an interrupted update finds a recent file.
func (p Payloads) restore(path string, data []byte, warn func(message string, err error)) error {
	writeErr := p.Write(path, data, 0o700)
	if writeErr == nil {
		return nil
	}
	staged := path + ".new"
	if info, err := os.Lstat(staged); err != nil || !info.Mode().IsRegular() {
		return writeErr
	}
	warn("remove the abandoned staged executable and retry the service payload restore", writeErr)
	if err := os.Remove(staged); err != nil {
		return errors.Join(writeErr, err)
	}
	return p.Write(path, data, 0o700)
}

// Prepare returns the payload that the launcher starts. It first removes
// abandoned executable staging files, so that a file that an interrupted write
// left cannot occupy the space that recovery needs, then recovers the
// selection and finally removes obsolete payloads. A failure of either removal
// goes to warn and never stops the start; a recovery failure is returned and
// the caller must not launch a payload. Recovery also reports to warn when it
// removes the staged executable to retry a failed restore write.
func (p Payloads) Prepare(warn func(message string, err error)) (Payload, error) {
	if err := p.PruneStaging(); err != nil {
		warn("remove abandoned service payload staging files", err)
	}
	payload, err := p.recover(warn)
	if err != nil {
		return Payload{}, err
	}
	if err := p.Prune(payload); err != nil {
		warn("remove obsolete service payloads", err)
	}
	return payload, nil
}

// PruneStaging removes only the abandoned executable staging files that
// stagingPayloadName matches, once they are older than stagingFileMinAge. It
// deletes no versioned payload, because the launcher knows which versions to
// keep only after Recover succeeded. The launcher calls it before Recover, so
// a stale staging file cannot block the writes of a recovery on a full volume.
func (p Payloads) PruneStaging() error {
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return err
	}
	var result error
	for _, entry := range entries {
		if entry.Type().IsRegular() && stagingPayloadName.MatchString(entry.Name()) {
			result = errors.Join(result, p.removeAged(entry))
		}
	}
	return result
}

// Prune keeps the selected executable and its predecessor. Both are kept
// even when startup fails. Files outside the launcher's versioned names stay.
// A versioned executable that is neither the selected nor the previous
// executable stays until it is at least stagingFileMinAge old, because setup
// writes the versioned executables before the selection record and another
// start can prune between those writes. It also removes temporary files that
// an interrupted atomic write left next to the executables or the selection
// record, once they are older than stagingFileMinAge.
func (p Payloads) Prune(selected Payload) error {
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return err
	}
	var result error
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if stagingPayloadName.MatchString(entry.Name()) || stagingSelectionName.MatchString(entry.Name()) {
			result = errors.Join(result, p.removeAged(entry))
			continue
		}
		match := oldPayloadName.FindStringSubmatch(entry.Name())
		if match == nil || match[1] == selected.Digest || match[1] == selected.previous {
			continue
		}
		result = errors.Join(result, p.removeAged(entry))
	}
	return result
}

// removeAged removes a file unless it is recent. The launcher prunes before it
// starts the payload, so no updater of this launch writes yet. The age guard
// still protects a file that another process writes during the scan: a staging
// file, or a versioned executable that setup writes before the selection
// record.
func (p Payloads) removeAged(entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if time.Since(info.ModTime()) < stagingFileMinAge {
		return nil
	}
	if err := os.Remove(filepath.Join(p.Dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// stagingFileMinAge is how long a temporary file or an unselected versioned
// executable must stay unmodified before Prune treats it as abandoned.
const stagingFileMinAge = 10 * time.Minute

var oldPayloadName = regexp.MustCompile(`^(?:payload|run)-([a-f0-9]{64})\.exe(?:\.(?:old|new))?$`)

// stagingPayloadName matches the temporary files that store.WriteFileAtomic
// creates for the payload writers: payload-<digest>.exe, run-<digest>.exe and
// the updater's run-<digest>.exe.new. The suffix is a decimal number. Only the
// working executable can carry .new: no writer stages payload-<digest>.exe.new,
// so a file with that name belongs to someone else and stays.
var stagingPayloadName = regexp.MustCompile(`^\.(?:payload-[a-f0-9]{64}\.exe|run-[a-f0-9]{64}\.exe(?:\.new)?)\.tmp-[0-9]+$`)

// stagingSelectionName matches the temporary file that store.WriteFileAtomic
// creates for the selection record: .selected.tmp-<n> with a decimal number.
// Only Prune removes it, after a successful Recover. PruneStaging leaves it,
// because the cleanup before Recover covers the executable staging names only.
var stagingSelectionName = regexp.MustCompile(`^\.` + regexp.QuoteMeta(payloadSelection) + `\.tmp-[0-9]+$`)

func validPayloadDigest(digest string) bool {
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == sha256.Size && hex.EncodeToString(decoded) == digest
}

// published reports whether the working executable contains different bytes.
// An abandoned .new or .old file does not count as publication.
func (p Payload) published() (bool, error) {
	f, err := os.Open(p.Path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(hash.Sum(nil)) != p.Digest, nil
}

func digestBytes(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
