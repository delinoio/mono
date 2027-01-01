// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guestlisten opens the listener of the guest helper. The guest
// helper listens on the hypervisor socket of the platform (vsock on
// Firecracker-class microVMs and on macOS hosts, a Hyper-V socket on Windows
// hosts) and never on a guest network interface. The test runtime of the
// device agent runs the guest helper as a host process and uses a unix
// socket or a loopback TCP listener instead.
//
// A listener spec is a URL-like string:
//
//	vsock://:1024       vsock port 1024; a Linux guest admits only the host
//	hvsock://<service>  Hyper-V socket service GUID; a Windows guest admits only the host
//	unix:///path/sock   unix domain socket
//	tcp://127.0.0.1:0   TCP, for tests only
package guestlisten

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Scheme names the transport of a listener spec.
type Scheme string

const (
	SchemeVsock  Scheme = "vsock"
	SchemeHvsock Scheme = "hvsock"
	SchemeUnix   Scheme = "unix"
	SchemeTCP    Scheme = "tcp"
)

// DefaultVsockPort is the vsock port of the guest helper. The device agent
// connects to this port.
const DefaultVsockPort uint32 = 1024

// vsockPortAny is VMADDR_PORT_ANY, which asks the kernel to choose a port.
const vsockPortAny = 1<<32 - 1

// The names of the private staging directory of listenLiteralAt and of the
// socket in it. They are short because a unix socket address is short.
const (
	stagingDirPrefix    = "."
	stagingDirRandomLen = 6
	stagedSocketName    = "s"
)

// DefaultSpec is the listener of the guest helper inside a sandbox guest.
var DefaultSpec = fmt.Sprintf("vsock://:%d", DefaultVsockPort)

// ErrUnsupported reports a transport that this platform does not provide.
var ErrUnsupported = errors.New("guestlisten: transport not supported on this platform")

// ErrAddressOccupied reports a unix listener path that holds an entry other
// than a socket. The listener never deletes such an entry. The message omits
// the path.
var ErrAddressOccupied = errors.New("guestlisten: unix socket path is occupied by a non-socket entry")

// ErrAddressInUse reports a unix listener path that a live listener serves.
// The listener never unlinks the socket file of a live listener, so the
// earlier listener keeps accepting connections. The message omits the path.
var ErrAddressInUse = errors.New("guestlisten: unix socket path is served by a live listener")

// ErrAddressReserved reports a unix listener path whose final element ends in
// the reserved sidecar suffix ".lock". The listener keeps the start lock of
// every unix path in the sidecar "<path>.lock" and never deletes it, so such a
// path could collide with the sidecar of another listener. The message omits
// the path.
var ErrAddressReserved = errors.New("guestlisten: unix socket path ends in the reserved .lock suffix")

// ErrProbeFailed reports that the listener could not tell whether the socket
// file at its unix path is stale. It leaves the file in place. The message
// omits the path.
var ErrProbeFailed = errors.New("guestlisten: probe unix socket failed")

// ErrBindFailed reports a failed bind of a unix socket. The message names
// the operating system cause but omits the socket path, which the OS error of
// the standard library would repeat.
var ErrBindFailed = errors.New("guestlisten: bind unix socket failed")

// errUnknownScheme reports a listener spec whose scheme names no transport.
var errUnknownScheme = errors.New("guestlisten: unknown listener scheme, want vsock, hvsock, unix or tcp")

// unixProbeTimeout bounds the connection attempt that tells a live listener
// from a stale socket file.
const unixProbeTimeout = time.Second

// Spec is a parsed listener spec.
type Spec struct {
	Scheme Scheme
	// Address is the unix socket path, the TCP host:port or the Hyper-V
	// service ID.
	Address string
	// Port is the vsock port.
	Port uint32
}

// Parse parses a listener spec. Its errors omit the spec and every part of it,
// because the spec can come from the environment and the errors are logged.
func Parse(spec string) (Spec, error) {
	scheme, rest, ok := strings.Cut(spec, "://")
	if !ok || rest == "" {
		return Spec{}, errors.New("guestlisten: listener spec must look like scheme://address")
	}
	s := Spec{Scheme: Scheme(scheme), Address: rest}
	switch s.Scheme {
	case SchemeVsock:
		portText := strings.TrimPrefix(rest, ":")
		port, err := strconv.ParseUint(portText, 10, 32)
		if err != nil || port == 0 || port == vsockPortAny {
			return Spec{}, errors.New("guestlisten: invalid vsock port")
		}
		s.Port = uint32(port)
		s.Address = ""
	case SchemeTCP:
		address, err := netip.ParseAddrPort(rest)
		if err != nil || address.Addr().Zone() != "" || !address.Addr().Unmap().IsLoopback() {
			return Spec{}, errors.New("guestlisten: TCP test listener requires a loopback IP address and a numeric port")
		}
	case SchemeUnix:
		if hasReservedUnixSuffix(rest) {
			return Spec{}, ErrAddressReserved
		}
	case SchemeHvsock:
	default:
		return Spec{}, errUnknownScheme
	}
	return s, nil
}

// hasReservedUnixSuffix reports whether the final path element of a unix
// listener address ends in the sidecar suffix. The comparison ignores ASCII
// letter case, because the file systems of macOS and Windows hosts fold case
// and would map "g.LOCK" to the sidecar of "g". A Linux abstract address
// (leading "@") has no filesystem entry and no sidecar, so it is never
// reserved.
func hasReservedUnixSuffix(address string) bool {
	if runtime.GOOS == "linux" && strings.HasPrefix(address, "@") {
		return false
	}
	// Both separators count on every platform: the Windows build uses
	// backslashes, and a backslash is an ordinary character elsewhere, so
	// the check errs towards rejecting.
	element := address[strings.LastIndexAny(address, `/\`)+1:]
	return len(element) >= len(unixLockSuffix) &&
		strings.EqualFold(element[len(element)-len(unixLockSuffix):], unixLockSuffix)
}

// Listen opens the listener that spec names.
func Listen(spec string) (net.Listener, error) {
	s, err := Parse(spec)
	if err != nil {
		return nil, err
	}
	switch s.Scheme {
	case SchemeVsock:
		return listenVsock(s.Port)
	case SchemeHvsock:
		return listenHvsock(s.Address)
	case SchemeUnix:
		// Hold the path lock from the probe to the end of the bind, so that
		// no other start removes or binds the path in between.
		release, err := lockUnixAddress(s.Address)
		if err != nil {
			return nil, err
		}
		defer release()
		if err := prepareUnixAddress(s.Address); err != nil {
			return nil, err
		}
		if runtime.GOOS == "darwin" && strings.HasPrefix(s.Address, "@") {
			return listenLiteralAt(s.Address)
		}
		bound, err := bindUnix(s.Address)
		if err != nil {
			return nil, err
		}
		if err := allowOwnerConnect(s.Address); err != nil {
			// The standard library removes the path that this call bound.
			_ = bound.Close()
			return nil, pathFreeError(ErrBindFailed, err)
		}
		return bound, nil
	case SchemeTCP:
		return net.Listen("tcp", s.Address)
	}
	return nil, errUnknownScheme
}

// isAbstractUnixAddress reports whether address names an abstract unix socket,
// which has no filesystem entry. Linux and Windows read a leading "@" that way;
// on macOS such a name is a literal path.
func isAbstractUnixAddress(address string) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "windows") && strings.HasPrefix(address, "@")
}

// bindUnix binds a unix listener at address and returns a path-free error.
func bindUnix(address string) (*net.UnixListener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		return nil, bindError(err)
	}
	return l, nil
}

// allowOwnerConnect adds the owner read and write bits to the socket file that
// a bind just created, when the process umask removed them. A connection needs
// write access to the socket file, so under a umask such as 0277 not even the
// owner could reach the listener. It changes no group or other bit; the
// directory of the socket decides who else can reach it. An abstract address
// has no file, and the mode bits do not apply on Windows. The caller holds the
// path lock (lockUnixAddress).
func allowOwnerConnect(address string) error {
	if runtime.GOOS == "windows" || isAbstractUnixAddress(address) {
		return nil
	}
	info, err := os.Lstat(address)
	if err != nil {
		return err
	}
	// Never follow an entry that replaced the bound socket: Chmod would
	// change the target of a symlink.
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm()&0o600 == 0o600 {
		return nil
	}
	return os.Chmod(address, info.Mode().Perm()|0o600)
}

// listenLiteralAt opens the listener of a literal "@" socket file of macOS and
// proves which socket file is its own. A lookup of address after a bind cannot
// prove that: another process can replace the entry in between, and Close would
// then remove the socket of that process. The listener therefore binds in a new
// 0700 directory with an unpredictable name next to address, records the
// identity of the socket file there, and only then publishes it at address
// with a hard link, which never replaces an existing entry. The caller holds
// the path lock (lockUnixAddress).
//
// An address that does not fit in a unix socket address fails as its bind
// would. A hard link accepts such a name, but no client could connect to it.
//
// When only the staging path does not fit, the listener binds address
// directly. It then cannot prove ownership, so Close leaves the socket file,
// and the next start removes it as stale.
func listenLiteralAt(address string) (net.Listener, error) {
	maxAddressLen := len(syscall.RawSockaddrUnix{}.Path)
	if len(address) >= maxAddressLen {
		return nil, pathFreeError(ErrBindFailed, syscall.EINVAL)
	}
	// Keep the directory part byte for byte. filepath.Dir would clean it, and
	// a cleaned ".." can name another directory behind a symlink.
	dir := address[:strings.LastIndexByte(address, '/')+1] + stagingDirPrefix + rand.Text()[:stagingDirRandomLen]
	staged := dir + "/" + stagedSocketName
	if len(staged) >= maxAddressLen {
		l, err := bindUnix(address)
		if err != nil {
			return nil, err
		}
		if afterUnixBind != nil {
			afterUnixBind()
		}
		if err := allowOwnerConnect(address); err != nil {
			_ = l.Close()
			return nil, pathFreeError(ErrBindFailed, err)
		}
		return unlinkingListener(l, address, "darwin", nil), nil
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, pathFreeError(ErrBindFailed, err)
	}
	// Removes the directory after its socket, which the defer below removes.
	defer func() { _ = os.Remove(dir) }()
	// The process umask can remove owner access from the new directory.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, pathFreeError(ErrBindFailed, err)
	}
	l, err := bindUnix(staged)
	if err != nil {
		return nil, err
	}
	// Close of the standard library would unlink the staged path, which is
	// gone by then.
	l.SetUnlinkOnClose(false)
	defer func() { _ = os.Remove(staged) }()
	info, err := publishSocket(staged, address)
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	if afterUnixBind != nil {
		afterUnixBind()
	}
	return unlinkingListener(l, address, "darwin", info), nil
}

// publishSocket makes the socket file at staged reachable at address too and
// returns its identity, which it reads before the publication. It never
// replaces an entry at address.
func publishSocket(staged, address string) (os.FileInfo, error) {
	// The hard link shares the mode, so the published socket is connectable
	// from its first moment.
	if err := allowOwnerConnect(staged); err != nil {
		return nil, pathFreeError(ErrBindFailed, err)
	}
	info, err := os.Lstat(staged)
	if err != nil {
		return nil, pathFreeError(ErrBindFailed, err)
	}
	if err := os.Link(staged, address); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, ErrAddressInUse
		}
		return nil, pathFreeError(ErrBindFailed, err)
	}
	return info, nil
}

// unlinkingListener returns the listener that Listen hands out for a bound
// unix address. goos selects the platform; the parameter exists so that tests
// cover both platform branches on any host. bound is the identity of the
// socket file that the listener created at address, or nil when that is
// unknown.
//
// Workaround for the standard library: UnixListener.Close never unlinks a
// path that starts with "@", because Go reads such a path as a Linux abstract
// address. On macOS a relative address "@name" binds a literal socket file,
// and Close would leave it behind. For that case only, the returned listener
// removes the socket file that this listener bound. The wrapper does not apply
// on Windows: the Go syscall package encodes a leading "@" as an abstract
// (null-prefixed) address there too, so the bind creates no file named
// "@name", and removing such a name could delete an unrelated entry. Remove
// this wrapper and listenLiteralAt when the standard library unlinks a literal
// "@" path on macOS. Every other address keeps the listener of the standard
// library and its own unlink.
func unlinkingListener(l net.Listener, address, goos string, bound os.FileInfo) net.Listener {
	unixListener, ok := l.(*net.UnixListener)
	if !ok || goos != "darwin" || !strings.HasPrefix(address, "@") {
		return l
	}
	return &literalAtListener{UnixListener: unixListener, path: address, bound: bound, unlink: true}
}

// literalAtListener is a unix listener on a socket file whose relative path
// starts with "@" on macOS (see unlinkingListener). It embeds the listener of the standard library, whose
// Close skips the unlink for such a path.
type literalAtListener struct {
	*net.UnixListener
	path string
	// bound is the socket file that the bind created, or nil when its
	// identity is unknown. Close then removes nothing.
	bound os.FileInfo

	mu     sync.Mutex
	unlink bool
	done   bool
}

// Addr returns the published address. The embedded listener would report the
// staging path that it bound.
func (l *literalAtListener) Addr() net.Addr {
	return &net.UnixAddr{Name: l.path, Net: "unix"}
}

// SetUnlinkOnClose sets whether Close removes the socket file, like
// UnixListener.SetUnlinkOnClose. The method of the embedded listener would
// change a flag that Close ignores for a path with a leading "@".
func (l *literalAtListener) SetUnlinkOnClose(unlink bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unlink = unlink
}

// Close removes the socket file that this listener bound, then closes the
// listener. Only the first call removes the file. It never removes an entry
// that another process put in place of the bound socket file.
func (l *literalAtListener) Close() error {
	l.mu.Lock()
	remove := l.unlink && !l.done && l.bound != nil
	l.done = true
	l.mu.Unlock()
	if remove {
		if current, err := os.Lstat(l.path); err == nil && os.SameFile(l.bound, current) {
			_ = os.Remove(l.path)
		}
	}
	return l.UnixListener.Close()
}

// errRemoveStaleSocket reports a stale socket file that the listener could not
// remove. The message omits the path.
var errRemoveStaleSocket = errors.New("guestlisten: remove stale unix socket failed")

// errInspectSocketPath reports a unix socket path that the listener could not
// inspect. The message omits the path.
var errInspectSocketPath = errors.New("guestlisten: inspect unix socket path failed")

// prepareUnixAddress clears the filesystem path of a unix listener. It
// removes only a stale socket file of an earlier run: a socket file that a
// live listener serves is never removed, because a new bind would take the
// path from that listener. It never deletes any other kind of entry. On Linux
// and Windows, a leading "@" names an abstract address: it has no filesystem
// entry, so it needs no check or cleanup, and a same-named file is unrelated.
// On macOS, such a name is a literal path. The caller holds the path lock
// (lockUnixAddress). The returned errors never contain the path, because the
// caller logs them.
func prepareUnixAddress(address string) error {
	if isAbstractUnixAddress(address) {
		return nil
	}
	info, err := os.Lstat(address)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errInspectSocketPath
	}
	if info.Mode().Type() != os.ModeSocket {
		return ErrAddressOccupied
	}
	// Probe the socket: a connection that succeeds, or that fails for any
	// reason other than "nobody listens", means a live listener (or an
	// unknown state), and the file stays.
	conn, err := net.DialTimeout("unix", address, unixProbeTimeout)
	if err == nil {
		_ = conn.Close()
		return ErrAddressInUse
	}
	if !isStaleSocketDialError(err) {
		return pathFreeError(ErrProbeFailed, err)
	}
	// Remove only the entry that the probe found. When another process
	// replaced it meanwhile, leave the new entry alone; the bind then fails
	// without taking the path of a live listener.
	current, err := os.Lstat(address)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errInspectSocketPath
	}
	if !sameSocket(info, current) {
		return ErrAddressInUse
	}
	if beforeUnixRemove != nil {
		beforeUnixRemove()
	}
	return removeStaleSocket(address, info)
}

// sameSocket reports whether current describes the socket file that probed
// describes. The modification time also tells a new socket from the removed
// one when the file system gives it the same inode number.
func sameSocket(probed, current os.FileInfo) bool {
	return current.Mode().Type() == os.ModeSocket && os.SameFile(probed, current) &&
		probed.ModTime().Equal(current.ModTime())
}

// removeStaleSocket removes the stale socket file probed at address. A check
// of the path followed by os.Remove would delete whatever entry holds the path
// by then, and the sidecar lock does not stop processes that do not take it.
// So it first moves the entry, in one rename, into a new private directory
// beside the path, and removes it there only when it is the probed socket. It
// moves any other entry back without overwriting anything.
func removeStaleSocket(address string, probed os.FileInfo) error {
	// Not filepath.Dir: it would resolve ".." textually, which can name
	// another directory than the one that holds the entry.
	parent, _ := filepath.Split(address)
	if parent == "" {
		parent = "."
	}
	dir, err := os.MkdirTemp(parent, ".guestlisten-stale-*")
	if err != nil {
		return errRemoveStaleSocket
	}
	// The directory goes away only when it is empty, so a moved entry that
	// could not go back stays in it.
	defer func() { _ = os.Remove(dir) }()
	// The umask of the process can remove owner access from a new directory.
	if err := os.Chmod(dir, 0o700); err != nil {
		return errRemoveStaleSocket
	}
	moved := dir + string(os.PathSeparator) + "entry"
	if err := os.Rename(address, moved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errRemoveStaleSocket
	}
	current, statErr := os.Lstat(moved)
	verified := statErr == nil && sameSocket(probed, current)
	if verified && os.Remove(moved) == nil {
		return nil
	}
	restoreErr := renameNoReplace(moved, address)
	var result error
	switch {
	case verified:
		result = errRemoveStaleSocket
	case statErr != nil:
		result = errInspectSocketPath
	default:
		result = ErrAddressInUse
	}
	if restoreErr != nil {
		return fmt.Errorf("%w: the entry of the path stays in a .guestlisten-stale directory beside it", result)
	}
	return result
}

// windowsConnRefused is WSAECONNREFUSED. The syscall package of Windows
// defines ECONNREFUSED as an invented value that a Winsock error never
// carries, so the Windows build matches the Winsock code itself.
const windowsConnRefused syscall.Errno = 10061

// isStaleSocketDialError reports whether a failed connection attempt to a
// socket file proves that no listener serves it: the connection was refused
// (the file remains after its listener ended) or the file vanished.
func isStaleSocketDialError(err error) bool {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	return runtime.GOOS == "windows" && errors.Is(err, windowsConnRefused)
}

// windowsAddrInUse is WSAEADDRINUSE. The syscall package of Windows defines
// EADDRINUSE as an invented value that a Winsock error never carries, so the
// Windows build matches the Winsock code itself.
const windowsAddrInUse syscall.Errno = 10048

// isAddrInUse reports whether err says that another listener holds the bind
// address. goos selects the Windows Winsock code; the parameter exists so that
// tests cover both platform branches on any host.
func isAddrInUse(err error, goos string) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	return goos == "windows" && errors.Is(err, windowsAddrInUse)
}

// bindError converts the error of a failed unix bind to an error without the
// socket path. An address-in-use error means that another listener won the
// path after the probe, which is the same condition as a live listener.
func bindError(err error) error {
	if isAddrInUse(err, runtime.GOOS) {
		return ErrAddressInUse
	}
	return pathFreeError(ErrBindFailed, err)
}

// pathFreeError returns an error that matches kind and, when err carries an
// operating system error number, that number (for errors.Is and errors.As).
// Its text is kind plus the text of that number, never the text of err,
// because the error of the net package repeats the socket path.
func pathFreeError(kind, err error) error {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return kind
	}
	return &causedError{kind: kind, errno: errno}
}

type causedError struct {
	kind  error
	errno syscall.Errno
}

func (e *causedError) Error() string { return e.kind.Error() + ": " + e.errno.Error() }

func (e *causedError) Unwrap() []error { return []error{e.kind, e.errno} }

// listenHvsock opens a Hyper-V socket listener on a service GUID. Windows
// guests of the Hyper-V runtime set it (hvsock_windows.go); a Linux guest of
// a Hyper-V host sees Hyper-V sockets as vsock and uses vsock:// instead.
var listenHvsock = func(string) (net.Listener, error) {
	return nil, fmt.Errorf("%w: Hyper-V sockets need a Windows guest", ErrUnsupported)
}

// peerRejecter is a listener that closes the connections of peers that it
// does not admit.
type peerRejecter interface {
	reportRejectedPeers(report func(peerCID uint32))
}

// ReportRejectedPeers makes l call report with the peer CID of every
// connection that it rejects. Only vsock listeners reject peers; other
// listeners never call report. Call it before the first Accept.
func ReportRejectedPeers(l net.Listener, report func(peerCID uint32)) {
	if r, ok := l.(peerRejecter); ok {
		r.reportRejectedPeers(report)
	}
}
