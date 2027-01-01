// SPDX-License-Identifier: FSL-1.1-ALv2

// Command release-manifest maintains the signed release manifest of the
// OwnSand device agent. The release workflow (.github/workflows/deploy.yml,
// through scripts/ci/release-binaries.sh) runs it; maintainers run it to
// create the release key pair. It imports only the standard library and
// repository packages that do, because the `sign` subcommand runs next to
// the release signing key.
//
// Usage:
//
//	release-manifest keygen <private-key-file>
//	release-manifest public-key < <private-key-file>
//	release-manifest check-keys
//	release-manifest add-release [--current <manifest> --current-signature <sig>]
//	    --version <version> --binary <name> --platforms <list>
//	    --artifacts <dir> --url-prefix <url> --out <manifest>
//	    [--installers | --macos-installer]
//	release-manifest sign-linux-image --arch <arch> --artifacts <dir>
//	release-manifest sign --manifest <manifest> --out <sig>
//	release-manifest verify --manifest <manifest> --signature <sig>
//
// `sign` reads the PKCS#8 PEM private key from the environment variable
// OWNSAND_AGENT_RELEASE_SIGNING_KEY. Exit codes: 0 success, 1 error, 2 usage
// error, 3 `add-release` refused a release that is older than one that the
// verified current manifest lists.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
)

// EnvSigningKey holds the PKCS#8 PEM Ed25519 release private key in the
// release signing step.
const EnvSigningKey = "OWNSAND_AGENT_RELEASE_SIGNING_KEY"

// builtinKeys returns the release public keys built into the agent. Tests
// replace it.
var builtinKeys = releasekeys.PublicKeys

// Exit codes of the command. scripts/ci/release-binaries.sh reads
// exitNewerRelease to tell a superseded release from a broken one.
const (
	exitSuccess      = 0
	exitError        = 1
	exitUsage        = 2
	exitNewerRelease = 3
)

type usageError struct{ error }

// exitCode returns the exit code of a command that ended with err.
func exitCode(err error) int {
	var usage usageError
	switch {
	case err == nil:
		return exitSuccess
	case errors.As(err, &usage):
		return exitUsage
	case errors.Is(err, errNewerRelease):
		return exitNewerRelease
	default:
		return exitError
	}
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	err := run(os.Args[1:], os.Stdin, os.Stdout, os.Getenv, logger)
	code := exitCode(err)
	switch code {
	case exitSuccess:
		return
	case exitUsage:
		fmt.Fprintln(os.Stderr, "release-manifest:", err)
	default:
		logger.Error("release manifest command failed", "error", err)
	}
	os.Exit(code)
}

func run(args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string, logger *slog.Logger) error {
	if len(args) == 0 {
		return usageError{errors.New("missing subcommand: keygen, public-key, check-keys, add-release, sign or verify")}
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], stdout, logger)
	case "public-key":
		return runPublicKey(args[1:], stdin, stdout)
	case "check-keys":
		return runCheckKeys(args[1:], logger)
	case "add-release":
		return runAddRelease(args[1:], logger)
	case "sign-linux-image":
		return runSignLinux(args[1:], getenv, logger)
	case "sign":
		return runSign(args[1:], getenv, logger)
	case "verify":
		return runVerify(args[1:], logger)
	}
	return usageError{fmt.Errorf("unknown subcommand %q", args[0])}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string, required ...string) error {
	if err := fs.Parse(args); err != nil {
		return usageError{fmt.Errorf("%s: %w", fs.Name(), err)}
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("%s: unexpected argument %q", fs.Name(), fs.Arg(0))}
	}
	for _, name := range required {
		if fs.Lookup(name).Value.String() == "" {
			return usageError{fmt.Errorf("%s: --%s is required", fs.Name(), name)}
		}
	}
	return nil
}

func loadBuiltinKeys() ([]ed25519.PublicKey, error) {
	keys, err := builtinKeys()
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errNoBuiltinKeys
	}
	return keys, nil
}

// keyFile is the part of *os.File that runKeygen uses.
type keyFile interface {
	Write([]byte) (int, error)
	Close() error
}

// keygenOps are the file system calls of runKeygen. Tests replace them to
// inject a write, close or cleanup failure.
type keygenOps struct {
	create func(name string) (keyFile, error)
	remove func(name string) error
}

var osKeygenOps = keygenOps{
	// O_EXCL makes the new file this attempt's own: it never opens, truncates
	// or later removes a file that existed before.
	create: func(name string) (keyFile, error) {
		return os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	},
	remove: os.Remove,
}

// runKeygen writes a new PKCS#8 PEM private key to a new file with mode 0600
// and prints the base64 public key for package releasekeys. Windows ignores
// the mode (the file gets the ACL of its directory), so the release process
// generates the key on Linux or macOS.
func runKeygen(args []string, stdout io.Writer, logger *slog.Logger) error {
	return runKeygenWith(args, stdout, logger, osKeygenOps)
}

func runKeygenWith(args []string, stdout io.Writer, logger *slog.Logger, ops keygenOps) error {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return usageError{errors.New("keygen: give the path of the new private key file")}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	f, err := ops.create(args[0])
	if err != nil {
		return fmt.Errorf("keygen: %w", err)
	}
	// A write or close failure leaves a partial or unusable key at a path
	// that the exclusive open would reject on the next attempt, so remove the
	// file this attempt created. The public key is not printed on failure.
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		return discardKeyFile(args[0], err, f.Close(), ops)
	}
	if err := f.Close(); err != nil {
		return discardKeyFile(args[0], err, nil, ops)
	}
	logger.Info("release key pair generated", "private_key_file", args[0])
	_, err = fmt.Fprintln(stdout, releasekeys.Encode(pub))
	return err
}

// discardKeyFile removes the partial key file after cause (and closeErr, the
// close error that followed a write failure) and returns the failure. When
// the removal fails too, the error names the path and joins every failure.
func discardKeyFile(path string, cause, closeErr error, ops keygenOps) error {
	err := fmt.Errorf("keygen: write %s: %w", path, cause)
	if closeErr != nil {
		err = errors.Join(err, fmt.Errorf("keygen: close %s: %w", path, closeErr))
	}
	if rmErr := ops.remove(path); rmErr != nil {
		return errors.Join(err, fmt.Errorf("keygen: remove %s: %w", path, rmErr))
	}
	return err
}

// tempFile is the part of *os.File that writeFileAtomic uses.
type tempFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
	Name() string
}

// fileOps are the file system calls of writeFileAtomic. Tests replace them to
// inject a failure.
type fileOps struct {
	createTemp func(dir, pattern string) (tempFile, error)
	chmod      func(name string, mode os.FileMode) error
	rename     func(oldpath, newpath string) error
	remove     func(name string) error
}

var osFileOps = fileOps{
	createTemp: func(dir, pattern string) (tempFile, error) { return os.CreateTemp(dir, pattern) },
	chmod:      os.Chmod,
	rename:     os.Rename,
	remove:     os.Remove,
}

// writeFileAtomic replaces path with data. It writes a temporary file in the
// same directory and renames it over path, so a failed write leaves the
// previous file (a manifest or a signature of an earlier run) with its old
// bytes. os.Rename replaces an existing file on Windows too.
func writeFileAtomic(path string, data []byte, perm os.FileMode, ops fileOps) (err error) {
	// The temporary name is fixed and short: deriving it from the destination
	// basename would exceed the file name limit (255 bytes on common
	// filesystems) for a valid destination whose basename is already long.
	f, err := ops.createTemp(filepath.Dir(path), ".release-manifest-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				f.Close()
			}
			ops.remove(name)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	closed = true
	if err = f.Close(); err != nil {
		return err
	}
	if err = ops.chmod(name, perm); err != nil {
		return err
	}
	return ops.rename(name, path)
}

func parsePrivateKey(pemBytes []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("the release private key is not a PKCS#8 PEM block")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the release private key is not a PKCS#8 private key")
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the release private key is not an Ed25519 key")
	}
	return priv, nil
}

func runPublicKey(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 0 {
		return usageError{errors.New("public-key: reads the private key from standard input and takes no arguments")}
	}
	pemBytes, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
	if err != nil {
		return err
	}
	priv, err := parsePrivateKey(pemBytes)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, releasekeys.Encode(priv.Public().(ed25519.PublicKey)))
	return err
}

func runCheckKeys(args []string, logger *slog.Logger) error {
	if len(args) != 0 {
		return usageError{errors.New("check-keys takes no arguments")}
	}
	keys, err := loadBuiltinKeys()
	if err != nil {
		return err
	}
	logger.Info("built-in release keys", "count", len(keys))
	return nil
}

func runAddRelease(args []string, logger *slog.Logger) error {
	fs := newFlagSet("add-release")
	current := fs.String("current", "", "current manifest (omit for the first release)")
	currentSig := fs.String("current-signature", "", "signature of the current manifest")
	version := fs.String("version", "", "release version")
	binary := fs.String("binary", "", "executable name")
	platformList := fs.String("platforms", "", "comma-separated <GOOS>-<GOARCH> list")
	artifacts := fs.String("artifacts", "", "directory with the executables")
	installers := fs.Bool("installers", false, "include signed macOS and Windows installers")
	macInstaller := fs.Bool("macos-installer", false, "include only the signed macOS installer")
	urlPrefix := fs.String("url-prefix", "", "download URL of the release assets")
	out := fs.String("out", "", "new manifest")
	if err := parseFlags(fs, args, "version", "binary", "platforms", "artifacts", "url-prefix", "out"); err != nil {
		return err
	}
	var selection installerSelection
	switch {
	case *installers && *macInstaller:
		return usageError{errors.New("add-release: --installers and --macos-installer are mutually exclusive")}
	case *installers:
		selection = allInstallers
	case *macInstaller:
		selection = macOSInstaller
	}
	if (*current == "") != (*currentSig == "") {
		return usageError{errors.New("add-release: give --current and --current-signature together")}
	}
	var ps []Platform
	for _, s := range strings.Split(*platformList, ",") {
		p, err := parsePlatform(strings.TrimSpace(s))
		if err != nil {
			return usageError{fmt.Errorf("add-release: %w", err)}
		}
		ps = append(ps, p)
	}
	keys, err := loadBuiltinKeys()
	if err != nil {
		return err
	}
	m := emptyManifest()
	var currentBytes []byte
	if *current != "" {
		currentBytes, err = readManifestFile(*current)
		if err != nil {
			return err
		}
		sigText, err := readSignatureFile(*currentSig)
		if err != nil {
			return err
		}
		if len(currentBytes) > maxManifestBytes {
			return errManifestTooLong
		}
		// Verify the current signature before extending the manifest.
		if err := verifySignature(currentBytes, sigText, keys); err != nil {
			return err
		}
		if m, err = decodeManifest(currentBytes); err != nil {
			return err
		}
	}
	r, err := newRelease(releaseInput{
		Version:     *version,
		Binary:      *binary,
		Platforms:   ps,
		ArtifactDir: *artifacts,
		Installers:  selection,
		URLPrefix:   *urlPrefix,
	})
	if err != nil {
		return err
	}
	previousSequence := m.Sequence
	if err := addRelease(m, r); err != nil {
		return err
	}
	// Agents compare the exact signed bytes when the sequence is unchanged.
	b := currentBytes
	if m.Sequence != previousSequence {
		b, err = m.encode()
		if err != nil {
			return err
		}
	}
	if err := writeFileAtomic(*out, b, 0o644, osFileOps); err != nil {
		return err
	}
	logger.Info("release added to the manifest", "version", r.Version, "platforms", len(r.Artifacts), "releases", len(m.Releases), "revoked_versions", len(m.RevokedVersions))
	return nil
}

func runSign(args []string, getenv func(string) string, logger *slog.Logger) error {
	fs := newFlagSet("sign")
	manifestPath := fs.String("manifest", "", "manifest to sign")
	out := fs.String("out", "", "signature file")
	if err := parseFlags(fs, args, "manifest", "out"); err != nil {
		return err
	}
	pemText := getenv(EnvSigningKey)
	if pemText == "" {
		return fmt.Errorf("%s is not set", EnvSigningKey)
	}
	priv, err := parsePrivateKey([]byte(pemText))
	if err != nil {
		return err
	}
	keys, err := loadBuiltinKeys()
	if err != nil {
		return err
	}
	manifestBytes, err := readManifestFile(*manifestPath)
	if err != nil {
		return err
	}
	if len(manifestBytes) > maxManifestBytes {
		return errManifestTooLong
	}
	if _, err := decodeManifest(manifestBytes); err != nil {
		return err
	}
	sigText, err := sign(manifestBytes, priv, keys)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(*out, sigText, 0o644, osFileOps); err != nil {
		return err
	}
	logger.Info("release manifest signed", "manifest", *manifestPath, "signature", *out)
	return nil
}

// readManifestInput reads a local manifest without reading more than one
// byte past maxManifestBytes. A result longer than maxManifestBytes marks an
// oversized input; the caller reports errManifestTooLong at the point that
// preserves its error precedence.
func readManifestInput(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
}

// readManifestFile opens path and reads it with readManifestInput.
func readManifestFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readManifestInput(f)
}

// readSignatureFile reads a signature file and refuses one that the agent
// would not download, so a signature that this tool accepts also verifies in
// the agent. It reads at most one byte more than the limit.
func readSignatureFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSignatureBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSignatureBytes {
		return nil, fmt.Errorf("%q: %w", path, errSignatureTooLong)
	}
	return b, nil
}

func runVerify(args []string, logger *slog.Logger) error {
	fs := newFlagSet("verify")
	manifestPath := fs.String("manifest", "", "manifest")
	sigPath := fs.String("signature", "", "signature file")
	if err := parseFlags(fs, args, "manifest", "signature"); err != nil {
		return err
	}
	keys, err := loadBuiltinKeys()
	if err != nil {
		return err
	}
	manifestBytes, err := readManifestFile(*manifestPath)
	if err != nil {
		return err
	}
	// The agent refuses a manifest above this size, so a larger one must
	// not verify even when its signature and structure are valid.
	if len(manifestBytes) > maxManifestBytes {
		return errManifestTooLong
	}
	sigText, err := readSignatureFile(*sigPath)
	if err != nil {
		return err
	}
	if err := verifySignature(manifestBytes, sigText, keys); err != nil {
		return err
	}
	m, err := decodeManifest(manifestBytes)
	if err != nil {
		return err
	}
	logger.Info("release manifest verified", "releases", len(m.Releases), "revoked_versions", len(m.RevokedVersions))
	return nil
}
