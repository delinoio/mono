// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode"
)

type purpose string

const (
	provider purpose = "provider"
	delivery purpose = "delivery"
)

type backend string

const (
	vault     backend = "vault"
	infisical backend = "infisical"
	awsStore  backend = "aws"
	google    backend = "google"
	azure     backend = "azure"
)

// SECRET_STORES is a JSON array of local bindings. Use independent
// service identities with read-only access to provider secrets and write-only
// access to dedicated delivery secrets. Authentication fields name environment
// variables. Operator configuration is never accepted over the management API.
type store struct {
	Workspace, Ref string
	Purpose        purpose
	// Origin approves the provider origin that can receive a secret with the
	// purpose provider. A delivery entry does not use it.
	Origin           string
	Backend          backend
	Secret, TokenEnv string
	// Vault KV v2 or Infisical v4 HTTPS origin.
	Endpoint string
	// Vault KV v2 mount and field. A write replaces the entire dedicated path.
	Mount, Field string
	// Google project or Infisical project, environment slug and folder path.
	Project, Environment, Path string
	// AWS Secrets Manager. TokenEnv is optional for non-session credentials.
	Region, AccessKeyEnv, SecretKeyEnv string
	// Azure Key Vault name.
	Vault string
}

var (
	component = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)
	dnsLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	envName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func origin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && raw == "https://"+u.Host
}

// providerOrigin accepts the origins that a provider base URL can have: HTTPS,
// or plain HTTP for localhost and loopback addresses.
func providerOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || raw != u.Scheme+"://"+u.Host {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// approves reports whether the binding permits a destination of a provider
// secret. It compares the scheme, host and port as written, without regard to
// case. A non-ASCII destination never matches, because case folding can equate
// different host names.
func (s store) approves(destination string) error {
	if s.Origin == "" {
		return ErrOriginMissing
	}
	u, err := url.Parse(destination)
	if err != nil || u.Host == "" {
		return ErrOriginMismatch
	}
	origin := u.Scheme + "://" + u.Host
	if strings.IndexFunc(origin, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 || !strings.EqualFold(s.Origin, origin) {
		return ErrOriginMismatch
	}
	return nil
}

// valid accepts a provider entry without an Origin, so that one entry from an
// earlier release does not disable the others. approves refuses its use.
func (s store) valid() bool {
	if s.Workspace == "" || !component.MatchString(s.Ref) || (s.Purpose != provider && s.Purpose != delivery) {
		return false
	}
	if s.Purpose == provider && s.Origin != "" && !providerOrigin(s.Origin) {
		return false
	}
	if s.Backend != awsStore || s.TokenEnv != "" {
		if !envName.MatchString(s.TokenEnv) {
			return false
		}
	}
	switch s.Backend {
	case vault, awsStore:
		for _, part := range strings.Split(s.Secret, "/") {
			if !component.MatchString(part) {
				return false
			}
		}
	default:
		if !component.MatchString(s.Secret) {
			return false
		}
	}
	switch s.Backend {
	case vault:
		return origin(s.Endpoint) && component.MatchString(s.Mount) && component.MatchString(s.Field)
	case infisical:
		return origin(s.Endpoint) && component.MatchString(s.Project) && component.MatchString(s.Environment) &&
			(s.Path == "" || (path.IsAbs(s.Path) && path.Clean(s.Path) == s.Path))
	case google:
		return component.MatchString(s.Project)
	case azure:
		return dnsLabel.MatchString(s.Vault)
	case awsStore:
		return dnsLabel.MatchString(s.Region) && envName.MatchString(s.AccessKeyEnv) && envName.MatchString(s.SecretKeyEnv)
	default:
		return false
	}
}

func lookup(workspace, ref string, p purpose) (store, error) {
	var stores []store
	decoder := json.NewDecoder(strings.NewReader(os.Getenv("SECRET_STORES")))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&stores) != nil || decoder.Decode(new(any)) != io.EOF {
		return store{}, ErrInvalid
	}
	var match store
	seen := make(map[[2]string]bool)
	for _, s := range stores {
		id := [2]string{s.Workspace, s.Ref}
		if !s.valid() || seen[id] {
			return store{}, ErrInvalid
		}
		seen[id] = true
		if s.Workspace == workspace && s.Ref == ref && s.Purpose == p {
			match = s
		}
	}
	if match.Ref == "" {
		return store{}, ErrInvalid
	}
	return match, nil
}
