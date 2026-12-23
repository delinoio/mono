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
//	vsock://:1024       vsock port 1024, any CID
//	hvsock://<service>  Hyper-V socket service GUID (Windows guests)
//	unix:///path/sock   unix domain socket
//	tcp://127.0.0.1:0   TCP, for tests only
package guestlisten

import (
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

// Parse parses a listener spec.
func Parse(spec string) (Spec, error) {
	scheme, rest, ok := strings.Cut(spec, "://")
	if !ok || rest == "" {
		return Spec{}, fmt.Errorf("guestlisten: spec %q must look like scheme://address", spec)
	}
	s := Spec{Scheme: Scheme(scheme), Address: rest}
	switch s.Scheme {
	case SchemeVsock:
		portText := strings.TrimPrefix(rest, ":")
		port, err := strconv.ParseUint(portText, 10, 32)
		if err != nil || port == 0 || port == vsockPortAny {
			return Spec{}, fmt.Errorf("guestlisten: invalid vsock port %q", portText)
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
		return Spec{}, fmt.Errorf("guestlisten: unknown scheme %q", scheme)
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
		bound, err := net.Listen("unix", s.Address)
		if err != nil {
			return nil, bindError(err)
		}
		l := unlinkingListener(bound, s.Address, runtime.GOOS)
		if err := allowOwnerConnect(s.Address); err != nil {
			// Close removes the socket file that this call bound.
			_ = l.Close()
			return nil, pathFreeError(ErrBindFailed, err)
		}
		return l, nil
	case SchemeTCP:
		return net.Listen("tcp", s.Address)
	}
	return nil, fmt.Errorf("guestlisten: unknown scheme %q", s.Scheme)
}

// isAbstractUnixAddress reports whether address names an abstract unix socket,
// which has no filesystem entry. Linux and Windows read a leading "@" that way;
// on macOS such a name is a literal path.
func isAbstractUnixAddress(address string) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "windows") && strings.HasPrefix(address, "@")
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

// unlinkingListener returns the listener that Listen hands out for a bound
// unix address. goos selects the platform; the parameter exists so that tests
// cover both platform branches on any host.
//
// Workaround for the standard library: UnixListener.Close never unlinks a
// path that starts with "@", because Go reads such a path as a Linux abstract
// address. On macOS a relative address "@name" binds a literal socket file,
// and Close would leave it behind. For that case only, the returned listener
// removes the socket file that this listener bound. The wrapper does not apply
// on Windows: the Go syscall package encodes a leading "@" as an abstract
// (null-prefixed) address there too, so the bind creates no file named
// "@name", and removing such a name could delete an unrelated entry. Remove
// this wrapper when the standard library unlinks a literal "@" path on macOS.
// Every other address keeps the listener of the standard library and its own
// unlink.
func unlinkingListener(l net.Listener, address, goos string) net.Listener {
	unixListener, ok := l.(*net.UnixListener)
	if !ok || goos != "darwin" || !strings.HasPrefix(address, "@") {
		return l
	}
	// Record the identity of the bound entry, so that Close removes only
	// that entry. When the lookup fails, Close leaves the path alone.
	info, err := os.Lstat(address)
	if err != nil || info.Mode().Type() != os.ModeSocket {
		info = nil
	}
	return &literalAtListener{UnixListener: unixListener, path: address, bound: info, unlink: true}
}

// literalAtListener is a unix listener on a socket file whose relative path
// starts with "@" on macOS (see unlinkingListener). It embeds the listener of the standard library, whose
// Close skips the unlink for such a path.
type literalAtListener struct {
	*net.UnixListener
	path string
	// bound is the socket file that the bind created, or nil when its
	// identity is unknown.
	bound os.FileInfo

	mu     sync.Mutex
	unlink bool
	done   bool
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
