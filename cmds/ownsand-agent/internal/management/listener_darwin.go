// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const socketPath = "/var/run/ownsand-agent.sock"

func listen(_ context.Context, owner string, info os.FileInfo, _ *slog.Logger) (net.Listener, error) {
	uid, err := strconv.ParseUint(owner, 10, 32)
	if err != nil || uid == 0 || strconv.FormatUint(uid, 10) != owner || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 || os.Geteuid() != 0 {
		return nil, errors.New("invalid desktop owner or grant permissions")
	}
	// Only the service instance that holds the machine lock can replace a
	// stale socket in the root-controlled run directory.
	if stale, err := os.Lstat(socketPath); err == nil {
		if stale.Mode()&os.ModeSocket == 0 || stale.Sys().(*syscall.Stat_t).Uid != 0 {
			return nil, errors.New("unexpected local management socket path")
		}
		if err := os.Remove(socketPath); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return listenUnix(socketPath)
}

func listenUnix(path string) (net.Listener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Kernel peer credentials below, rather than a shared local group,
	// authorize the single designated desktop user.
	if err := os.Chmod(path, 0666); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func authorized(conn net.Conn, owner string) bool {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var allowed bool
	err = raw.Control(func(fd uintptr) {
		creds, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		allowed = err == nil && strconv.FormatUint(uint64(creds.Uid), 10) == owner
	})
	return err == nil && allowed
}
