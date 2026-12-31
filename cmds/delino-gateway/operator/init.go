// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	initDirectory = "delino-gateway"
	initImage     = "ghcr.io/delinoio/mono/delino-gateway"
	composeName   = "compose.yaml"
	envName       = ".env"
	ignoreName    = ".gitignore"
)

type initStatus string

const (
	initCreated initStatus = "created"
	initExists  initStatus = "exists"
	initPlanned initStatus = "planned"
)

type initFile struct {
	Name   string
	Status initStatus
}

type initResult struct {
	Directory string
	// Image and URL are empty for an existing installation because init does
	// not interpret a compose file that the operator can have edited.
	Image string `json:",omitempty"`
	URL   string `json:",omitempty"`
	Files []initFile
}

type initOptions struct {
	directory, image string
	port             int
	dryRun           bool
}

var (
	// releaseVersion matches the tags that the packaging command accepts.
	releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9]+([.-][A-Za-z0-9]+)*)?$`)
	// imageReference also keeps the reference a plain YAML scalar without
	// Compose interpolation.
	imageReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*[A-Za-z0-9]$`)
	masterKeyLine  = regexp.MustCompile(`(?m)^MASTER_KEY=.`)
)

func parseInit(args []string) (initOptions, error) {
	o := initOptions{directory: initDirectory, port: 8080}
	named := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "--dry-run":
			o.dryRun = true
		case arg == "--image" || arg == "--port":
			if len(args) == 0 || args[0] == "" {
				return o, errors.New("missing option value")
			}
			value := args[0]
			args = args[1:]
			if arg == "--image" {
				if !imageReference.MatchString(value) {
					return o, errors.New("--image must be a container image reference")
				}
				o.image = value
				continue
			}
			port, err := strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 {
				return o, errors.New("--port must be a number from 1 to 65535")
			}
			o.port = port
		case strings.HasPrefix(arg, "-") || arg == "" || named:
			return o, errors.New("invalid init options. Use init [DIR] [--image REF] [--port PORT] [--dry-run]")
		default:
			o.directory, named = filepath.Clean(arg), true
		}
	}
	return o, nil
}

func (o options) initialize(out io.Writer) error {
	settings, err := parseInit(o.args[1:])
	if err != nil {
		return err
	}
	result, err := settings.create()
	if err != nil {
		return err
	}
	if o.json {
		return json.NewEncoder(out).Encode(result)
	}
	_, err = io.WriteString(out, result.text())
	return err
}

func (o initOptions) create() (initResult, error) {
	result := initResult{Directory: o.directory}
	existing, err := o.existing()
	if err != nil {
		return result, err
	}
	if existing {
		result.Files = []initFile{{composeName, initExists}, {envName, initExists}}
		return result, nil
	}
	if o.image == "" {
		if !releaseVersion.MatchString(version) {
			return result, errors.New("this development build has no published image. Build an image and pass it with --image")
		}
		o.image = initImage + ":" + version
	}
	result.Image = o.image
	result.URL = "http://127.0.0.1:" + strconv.Itoa(o.port)

	// rand.Read never returns an error.
	var project [4]byte
	var password, key [32]byte
	rand.Read(project[:])
	rand.Read(password[:])
	rand.Read(key[:])
	files := []struct{ name, content string }{
		// Exclude the secrets from version control before they exist.
		{ignoreName, envName + "\n"},
		// Write the key before the compose file. A gateway cannot start without it.
		{envName, fmt.Sprintf(envTemplate, base64.StdEncoding.EncodeToString(key[:]), hex.EncodeToString(password[:]))},
		{composeName, fmt.Sprintf(composeTemplate, hex.EncodeToString(project[:]), o.image, o.port)},
	}
	if o.dryRun {
		for _, file := range files {
			status := initPlanned
			if _, err := os.Lstat(filepath.Join(o.directory, file.name)); err == nil {
				if err := checkIgnore(o.directory); err != nil {
					return result, err
				}
				status = initExists
			}
			result.Files = append(result.Files, initFile{file.name, status})
		}
		return result, nil
	}
	if err := os.MkdirAll(o.directory, 0o700); err != nil {
		return result, errors.New("could not create the installation directory")
	}
	var written []string
	for _, file := range files {
		path := filepath.Join(o.directory, file.name)
		err := writeNew(path, file.content)
		if errors.Is(err, fs.ErrExist) && file.name == ignoreName {
			// This file is the first one, so a refusal leaves no secret behind.
			if err := checkIgnore(o.directory); err != nil {
				return result, err
			}
			result.Files = append(result.Files, initFile{file.name, initExists})
			continue
		}
		if err != nil {
			// Remove only the files of this call. No database uses them yet.
			for _, path := range written {
				_ = os.Remove(path)
			}
			if errors.Is(err, fs.ErrExist) {
				return result, fmt.Errorf("%s appeared during init. Nothing was overwritten. Run init again", file.name)
			}
			return result, fmt.Errorf("could not write %s", file.name)
		}
		written = append(written, path)
		result.Files = append(result.Files, initFile{file.name, initCreated})
	}
	return result, nil
}

// checkIgnore refuses an existing .gitignore that leaves .env eligible for a
// commit. init does not change the file, because it belongs to the operator.
func checkIgnore(directory string) error {
	path := filepath.Join(directory, ignoreName)
	// Git does not follow a linked .gitignore.
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() {
		var content []byte
		if content, err = os.ReadFile(path); err == nil && ignoresEnv(string(content)) {
			return nil
		}
	}
	if err != nil {
		return errors.New("could not read the existing .gitignore")
	}
	return errors.New("the existing .gitignore does not exclude .env. Add a line with .env at the end of that file, or choose another directory")
}

// ignoresEnv applies the gitignore rules to a file named .env in the directory
// of the ignore file. The last matching pattern decides.
func ignoresEnv(content string) bool {
	ignored := false
	for line := range strings.SplitSeq(content, "\n") {
		pattern := strings.TrimRight(strings.TrimSuffix(line, "\r"), " ")
		pattern, negated := strings.CutPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "/")
		for strings.HasPrefix(pattern, "**/") {
			pattern = strings.TrimPrefix(pattern, "**/")
		}
		// A remaining slash limits the pattern to a directory or its content.
		// A comment starts with "#" and cannot match.
		if strings.Contains(pattern, "/") {
			continue
		}
		// Git also accepts "!" to negate a character class.
		matched, err := pathpkg.Match(strings.ReplaceAll(pattern, "[!", "[^"), envName)
		if matched || err != nil && negated {
			ignored = !negated
		}
	}
	return ignored
}

// existing reports a complete installation. It refuses a partial one, because
// a new key or database password cannot open the data of the old volume, and
// a directory that belongs to another Compose project.
func (o initOptions) existing() (bool, error) {
	present := func(name string) (bool, error) {
		_, err := os.Lstat(filepath.Join(o.directory, name))
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, errors.New("could not read the installation directory")
		}
		return true, nil
	}
	for _, name := range []string{"compose.yml", "docker-compose.yaml", "docker-compose.yml", "compose.override.yaml", "compose.override.yml", "docker-compose.override.yaml", "docker-compose.override.yml"} {
		// Operators can add an override to an installation of this command.
		if strings.Contains(name, "override") {
			if own, err := present(composeName); err != nil || own {
				continue
			}
		}
		if found, err := present(name); err != nil || found {
			if err == nil {
				err = fmt.Errorf("the directory already contains %s. Choose another directory", name)
			}
			return false, err
		}
	}
	compose, err := present(composeName)
	if err != nil {
		return false, err
	}
	env, err := present(envName)
	if err != nil {
		return false, err
	}
	switch {
	case !compose && !env:
		return false, nil
	case compose && !env:
		return false, errors.New("compose.yaml exists without .env. Restore .env from your backup, because a new key cannot read the existing data. For a new installation, choose another directory")
	case !compose:
		return false, errors.New(".env exists without compose.yaml. Restore compose.yaml from your backup. For a new installation, choose another directory")
	}
	content, err := os.ReadFile(filepath.Join(o.directory, envName))
	if err != nil {
		return false, errors.New("could not read the existing .env")
	}
	if !masterKeyLine.Match(content) {
		return false, errors.New("the directory contains another Compose project. Choose another directory")
	}
	return true, nil
}

// writeNew creates a private file and never follows or replaces an existing
// path.
func writeNew(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, content)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func (r initResult) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Directory: %s\n", escaped(r.Directory))
	planned, exists := false, false
	for _, file := range r.Files {
		planned = planned || file.Status == initPlanned
		exists = exists || file.Status == initExists && file.Name == envName
		fmt.Fprintf(&b, "  %-12s %s\n", file.Name, file.Status)
	}
	if r.Image != "" {
		fmt.Fprintf(&b, "Image: %s\nURL: %s\n", r.Image, r.URL)
	}
	if planned {
		b.WriteString("\nDry run. No file was written.\n")
		return b.String()
	}
	if exists {
		b.WriteString("\nThis directory already contains an installation. Nothing was changed.\n")
	}
	fmt.Fprintf(&b, nextSteps, shellQuote(r.Directory))
	return b.String()
}

func shellQuote(s string) string {
	if strings.HasPrefix(s, "-") {
		s = "./" + s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const nextSteps = `
WARNING: .env holds MASTER_KEY. If you lose this file, nobody can read the data
in the database again. Store a copy in a secret manager, apart from database
backups. Do not commit the file or show its content.

Next steps in Bash:

  1. Start PostgreSQL and the gateway.

     cd %s
     docker compose up -d --wait

  2. Create the owner once. A person types the password, from 12 to 1024 bytes.
     The command does not show the password or the session.

     IFS= read -rs -p 'Owner password: ' password; printf '\n'
     printf '%%s\n' "$password" |
       docker compose run --rm -T gateway bootstrap owner@example.org --json >/dev/null
     unset password

  3. Open the gateway URL and sign in. Put a TLS endpoint in front of the
     gateway before you allow remote access.
`

const envTemplate = `# Secrets of this Delino Gateway installation.
# If you lose MASTER_KEY, nobody can read the data in the database again.
# Store a copy apart from database backups and never commit this file.
MASTER_KEY=%s
# PostgreSQL stores this password when it creates the volume. A later change of
# this line alone breaks the connection.
GATEWAY_DATABASE_PASSWORD=%s
`

const composeTemplate = `# Delino Gateway installation, written by "delino-gateway init".
# The random suffix keeps this installation and its volume apart from others.
# If you change the name, Compose starts with an empty database.
name: delino-gateway-%s

services:
  gateway:
    # To upgrade, back up the database, change the tag, then run
    # "docker compose up -d --wait".
    image: %s
    restart: unless-stopped
    # Give requests in progress time to finish.
    stop_grace_period: 35s
    depends_on:
      postgres:
        condition: service_healthy
    # env_file supplies MASTER_KEY. Unlike "${MASTER_KEY}", it does not take a
    # different key from the shell that runs Compose.
    env_file: .env
    environment:
      DATABASE_URL: postgres://delino_gateway:${GATEWAY_DATABASE_PASSWORD:?}@postgres:5432/delino_gateway?sslmode=disable
    ports:
      # Only this host can connect. Put a TLS endpoint in front of the gateway
      # before you allow remote access.
      - "127.0.0.1:%d:8080"

  postgres:
    # Keep the major version. A new major version cannot read this volume.
    image: postgres:17-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: delino_gateway
      POSTGRES_DB: delino_gateway
      POSTGRES_PASSWORD: ${GATEWAY_DATABASE_PASSWORD:?}
    volumes:
      - postgres:/var/lib/postgresql/data
    # No port is published. Only the gateway container can connect.
    healthcheck:
      # Use TCP, because the temporary server of the first start listens only on
      # a socket.
      test: ["CMD", "pg_isready", "-h", "127.0.0.1", "-U", "delino_gateway", "-d", "delino_gateway"]
      interval: 2s
      timeout: 5s
      retries: 30

volumes:
  postgres:
`
