// SPDX-License-Identifier: FSL-1.1-ALv2

// Package releases refreshes the agent release catalog from the signed
// cumulative manifest. It never downloads or installs executable artifacts.
package releases

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
	"github.com/delinoio/mono/internal/semver"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

type platform struct {
	os   ownsandv1.HostOs
	arch ownsandv1.Arch
}

// The release tool accepts these GOOS-GOARCH pairs.
var platforms = map[string]platform{
	"linux-amd64":   {ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64},
	"linux-arm64":   {ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_ARM64},
	"darwin-amd64":  {ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_AMD64},
	"darwin-arm64":  {ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64},
	"windows-amd64": {ownsandv1.HostOs_HOST_OS_WINDOWS, ownsandv1.Arch_ARCH_AMD64},
	"windows-arm64": {ownsandv1.HostOs_HOST_OS_WINDOWS, ownsandv1.Arch_ARCH_ARM64},
}

type row struct {
	version string
	platform
	isDefault, revoked bool
}

func validArtifact(a releasemanifest.Artifact) bool {
	if len(a.SHA256) != sha256.Size*2 || strings.ToLower(a.SHA256) != a.SHA256 {
		return false
	}
	if _, err := hex.DecodeString(a.SHA256); err != nil {
		return false
	}
	u, err := url.Parse(a.URL)
	if err != nil || !strings.HasPrefix(a.URL, "https://") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(a.URL, " \t\r\n") {
		return false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	return true
}

func catalog(m *releasemanifest.Manifest) ([]row, error) {
	if m.Sequence == 0 {
		return nil, errors.New("missing manifest sequence")
	}
	revoked := make(map[string]bool)
	for _, v := range m.RevokedVersions {
		if _, err := semver.Parse(v); err != nil {
			return nil, errors.New("invalid revoked version")
		}
		revoked[strings.TrimPrefix(v, "v")] = true
	}

	var rows []row
	seen := make(map[string]bool)
	defaults := make(map[platform]bool)
	for _, r := range m.Releases {
		v, err := semver.Parse(r.Version)
		if err != nil || v.Pre != "" || strings.HasPrefix(r.Version, "v") || seen[r.Version] || len(r.Artifacts) == 0 {
			return nil, errors.New("invalid or duplicate release")
		}
		seen[r.Version] = true
		included := make(map[platform]bool)
		for _, a := range r.Artifacts {
			p, ok := platforms[a.Platform]
			if !ok || included[p] || !validArtifact(a) {
				return nil, errors.New("invalid or duplicate release artifact")
			}
			included[p] = true
			if r.Default {
				if defaults[p] || revoked[r.Version] {
					return nil, errors.New("ambiguous or revoked default")
				}
				defaults[p] = true
			}
			if !revoked[r.Version] {
				rows = append(rows, row{version: r.Version, platform: p, isDefault: r.Default})
			}
		}
	}
	if len(defaults) == 0 {
		return nil, errors.New("no default release")
	}
	// Revocations cover all platforms, including versions no longer in
	// releases. The agent compares by SemVer, while the DB keys are text.
	for v := range revoked {
		for _, p := range platforms {
			rows = append(rows, row{version: v, platform: p, revoked: true}, row{version: "v" + v, platform: p, revoked: true})
		}
	}
	return rows, nil
}

var errRollback = errors.New("older or conflicting agent manifest")

// publish serializes refreshes across restarts and overlapping instances.
// No network request to the release host runs inside the transaction.
func publish(ctx context.Context, database *db.DB, sequence uint64, digest [sha256.Size]byte, rows []row) (bool, error) {
	var changed bool
	err := database.InTx(ctx, func(tx pgx.Tx) error {
		var stored string
		var previous []byte
		if err := tx.QueryRow(ctx, "SELECT sequence::text, digest FROM agent_release_checkpoint WHERE singleton FOR UPDATE").Scan(&stored, &previous); err != nil {
			return err
		}
		highest, err := strconv.ParseUint(stored, 10, 64)
		if err != nil {
			return err
		}
		if sequence < highest || sequence == highest && !bytes.Equal(digest[:], previous) {
			return errRollback
		}
		if sequence == highest {
			return nil
		}
		if _, err = tx.Exec(ctx, "DELETE FROM agent_releases"); err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"agent_releases"}, []string{"version", "host_os", "arch", "is_default", "revoked"},
			pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
				r := rows[i]
				return []any{r.version, int16(r.os), int16(r.arch), r.isDefault, r.revoked}, nil
			}))
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE agent_release_checkpoint SET sequence = $1::text::numeric, digest = $2 WHERE singleton", strconv.FormatUint(sequence, 10), digest[:]); err != nil {
			return err
		}
		changed = true
		return events.Write(ctx, tx, events.Event{Kind: events.KindAgentReleasesChanged})
	})
	return changed && err == nil, err
}
