// SPDX-License-Identifier: FSL-1.1-ALv2

// Package config holds the agent configuration. Every setting comes from a
// command-line flag or an OWNSAND_AGENT_* environment variable; the
// control plane origin is also recorded in the state directory at
// enrollment.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/delinoio/mono/cmds/internal/loglevel"
	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
)

// Environment variables of the agent.
const (
	EnvStateDir           = "OWNSAND_AGENT_STATE_DIR"
	EnvAPIURL             = "OWNSAND_AGENT_API_URL"
	EnvRuntime            = "OWNSAND_AGENT_RUNTIME"
	EnvGuestBinary        = "OWNSAND_AGENT_GUEST_BINARY"
	EnvReleaseManifestURL = "OWNSAND_AGENT_RELEASE_MANIFEST_URL"
	EnvReleasePublicKeys  = "OWNSAND_AGENT_RELEASE_PUBLIC_KEYS"
	EnvLogLevel           = "OWNSAND_AGENT_LOG_LEVEL"
	EnvFirecrackerBinary  = "OWNSAND_AGENT_FIRECRACKER_BINARY"
	EnvLinuxKernel        = "OWNSAND_AGENT_LINUX_KERNEL"
	EnvLinuxRootfs        = "OWNSAND_AGENT_LINUX_ROOTFS"
	EnvMemoryStatePause   = "OWNSAND_AGENT_MEMORY_STATE_PAUSE"
)

// EnvNames lists every environment variable of the agent. The service
// definitions carry these variables into the service environment; add a
// new variable to this list together with its constant. The first seven
// names keep the order in which service definitions have always listed
// them.
var EnvNames = []string{
	EnvStateDir,
	EnvAPIURL,
	EnvRuntime,
	EnvGuestBinary,
	EnvReleaseManifestURL,
	EnvReleasePublicKeys,
	EnvLogLevel,
	EnvFirecrackerBinary,
	EnvLinuxKernel,
	EnvLinuxRootfs,
	EnvMemoryStatePause,
}

// DefaultAPIURL is the production control plane origin of the agent: the
// relay host of ownsand-api. It serves the agent channel, the relay
// connection and STUN without an HTTP proxy, because they need HTTP/2 from
// end to end or the VPS address (see the host names rule in
// docs/servers-ownsand-api-foundation.md).
const DefaultAPIURL = "https://ownsand-relay.api.delino.io"

// LegacyAPIURL is the production API host that agents recorded at
// enrollment before the relay host existed. It may go through an HTTP proxy
// that cannot carry the agent channel, so RunAPIURL replaces it.
const LegacyAPIURL = "https://ownsand.api.delino.io"

// RunAPIURL returns the control plane origin that `run` uses for the origin
// saved at enrollment: DefaultAPIURL when saved is the legacy production
// API host LegacyAPIURL (in any letter case, with the default port, a
// zero-padded 443 or a trailing "/"), and saved otherwise. The second result reports the
// replacement. The agent does not rewrite the saved origin, so an earlier
// agent version that reads it again keeps working while the API host has
// no HTTP proxy.
//
// Workaround scope: only the saved enrollment origin; OWNSAND_AGENT_API_URL
// still wins. Remove it once no enrolled device records the legacy origin.
func RunAPIURL(saved string) (string, bool) {
	u, err := url.Parse(saved)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(saved, "?#") || (u.Path != "" && u.Path != "/") {
		return saved, false
	}
	// Compare the port numerically: a zero-padded "0443" names port 443.
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n != 443 {
			return saved, false
		}
	}
	if !strings.EqualFold(u.Hostname(), "ownsand.api.delino.io") {
		return saved, false
	}
	return DefaultAPIURL, true
}

// DefaultReleaseManifestURL is the signed release manifest that the release
// workflow publishes (deploy.updateManifest.publicUrl in
// cmds/ownsand-agent/package.json). OWNSAND_AGENT_RELEASE_MANIFEST_URL
// replaces it.
const DefaultReleaseManifestURL = releasemanifest.DefaultURL

// RuntimeKind selects the sandbox runtime backend.
type RuntimeKind int

const (
	RuntimeKindUnspecified RuntimeKind = iota
	// RuntimeKindFirecracker runs each sandbox in a Firecracker microVM
	// (Linux hosts).
	RuntimeKindFirecracker
	// RuntimeKindProcess runs the real guest helper as a host process for
	// each sandbox. It is a test runtime: it gives no isolation and must
	// never serve real workloads. End-to-end tests use it where no
	// hypervisor is available.
	RuntimeKindProcess
	// RuntimeKindVirtualization selects the Virtualization.framework backend
	// for macOS builds with cgo.
	RuntimeKindVirtualization
	// RuntimeKindHyperV selects the Windows backend that uses Hyper-V
	// through the Host Compute Service.
	RuntimeKindHyperV
)

func (k RuntimeKind) String() string {
	switch k {
	case RuntimeKindFirecracker:
		return "firecracker"
	case RuntimeKindProcess:
		return "process"
	case RuntimeKindVirtualization:
		return "virtualization"
	case RuntimeKindHyperV:
		return "hyperv"
	}
	return "unspecified"
}

// ParseRuntimeKind parses a runtime name.
func ParseRuntimeKind(s string) (RuntimeKind, error) {
	switch s {
	case "firecracker":
		return RuntimeKindFirecracker, nil
	case "process":
		return RuntimeKindProcess, nil
	case "virtualization":
		return RuntimeKindVirtualization, nil
	case "hyperv":
		return RuntimeKindHyperV, nil
	}
	return RuntimeKindUnspecified, fmt.Errorf("config: unknown runtime %q (want firecracker, virtualization, hyperv or process)", s)
}

// DefaultRuntime returns the production runtime of the host OS.
func DefaultRuntime() RuntimeKind {
	switch runtime.GOOS {
	case "linux":
		return RuntimeKindFirecracker
	case "darwin":
		return RuntimeKindVirtualization
	case "windows":
		return RuntimeKindHyperV
	}
	return RuntimeKindUnspecified
}

// Config is the agent configuration.
type Config struct {
	StateDir string
	// APIURLOverride replaces the control plane origin recorded at
	// enrollment, when set.
	APIURLOverride string
	Runtime        RuntimeKind
	// GuestBinary is the guest helper binary of the process runtime.
	GuestBinary        string
	ReleaseManifestURL string
	// ReleasePublicKeys are added to the built-in release keys.
	ReleasePublicKeys []ed25519.PublicKey
	LogLevel          slog.Level
	// Firecracker runtime: the firecracker executable and the Linux base
	// image. Empty image paths mean images/linux/ in the state directory.
	FirecrackerBinary string
	LinuxKernel       string
	LinuxRootfs       string
	// MemoryStatePause offers the memory-state pause of a VM runtime. It is off
	// by default until its save and restore, also after a host reboot, are
	// verified on real hosts. The process test runtime always offers its pause.
	MemoryStatePause bool
}

// DefaultStateDir returns the state directory of the host OS.
func DefaultStateDir() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/ownsand-agent"
	case "windows":
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "ownsand-agent")
	}
	return "/var/lib/ownsand-agent"
}

// Lookup reads an environment variable.
type Lookup func(string) (string, bool)

type envError struct {
	setting string
	reason  string
	err     error
}

func (e *envError) Error() string { return e.err.Error() }

// RedactedError describes a FromEnv error without including environment values.
func RedactedError(err error) string {
	var invalid *envError
	if errors.As(err, &invalid) {
		return fmt.Sprintf("invalid %s: %s", invalid.setting, invalid.reason)
	}
	return "could not parse environment configuration"
}

// FromEnv builds the configuration from environment variables and
// defaults.
func FromEnv(lookup Lookup) (Config, error) {
	get := func(name string) string {
		v, _ := lookup(name)
		return strings.TrimSpace(v)
	}
	// getPath keeps a nonblank path byte for byte, because leading and
	// trailing spaces can be part of a real file name. A blank value
	// means the setting is unset.
	getPath := func(name string) string {
		v, _ := lookup(name)
		if strings.TrimSpace(v) == "" {
			return ""
		}
		return v
	}
	stateDir := getPath(EnvStateDir)
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	cfg := Config{
		StateDir:           stateDir,
		APIURLOverride:     get(EnvAPIURL),
		GuestBinary:        getPath(EnvGuestBinary),
		ReleaseManifestURL: get(EnvReleaseManifestURL),
		Runtime:            DefaultRuntime(),
		FirecrackerBinary:  getPath(EnvFirecrackerBinary),
		LinuxKernel:        getPath(EnvLinuxKernel),
		LinuxRootfs:        getPath(EnvLinuxRootfs),
	}
	if cfg.ReleaseManifestURL == "" {
		cfg.ReleaseManifestURL = DefaultReleaseManifestURL
	}
	if v := get(EnvRuntime); v != "" {
		kind, err := ParseRuntimeKind(v)
		if err != nil {
			return Config{}, &envError{EnvRuntime, "expected firecracker, virtualization, hyperv or process", err}
		}
		cfg.Runtime = kind
	}
	if v := get(EnvLogLevel); v != "" {
		level, err := loglevel.Parse(v)
		if err != nil {
			return Config{}, &envError{EnvLogLevel, "expected debug, info, warn or error", fmt.Errorf("config: invalid %s %q", EnvLogLevel, v)}
		}
		cfg.LogLevel = level
	}
	if v := get(EnvMemoryStatePause); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, &envError{EnvMemoryStatePause, "expected true or false", fmt.Errorf("config: invalid %s %q", EnvMemoryStatePause, v)}
		}
		cfg.MemoryStatePause = enabled
	}
	keys, err := ParsePublicKeys(get(EnvReleasePublicKeys))
	if err != nil {
		return Config{}, &envError{EnvReleasePublicKeys, "expected a comma-separated list of base64 Ed25519 public keys", err}
	}
	cfg.ReleasePublicKeys = keys
	return cfg, nil
}

// ParsePublicKeys parses a comma-separated list of base64 (standard or URL
// alphabet, padded or not) Ed25519 public keys. A blank value yields no keys; a
// nonblank value that holds no key (for example only separators) is an error.
func ParsePublicKeys(s string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var raw []byte
		var err error
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if raw, err = enc.DecodeString(part); err == nil {
				break
			}
		}
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("config: %s holds a value that is not a base64 Ed25519 public key", EnvReleasePublicKeys)
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	if len(keys) == 0 && strings.TrimSpace(s) != "" {
		return nil, fmt.Errorf("config: %s holds separators but no base64 Ed25519 public key", EnvReleasePublicKeys)
	}
	return keys, nil
}
