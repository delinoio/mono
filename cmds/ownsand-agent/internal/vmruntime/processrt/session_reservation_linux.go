// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"golang.org/x/sys/unix"
)

const (
	guestBootstrapArg = "--ownsand-process-runtime-guest-bootstrap"
	sessionKeeperArg  = "--ownsand-process-runtime-session-keeper"
)

func init() {
	if !version.IsDevelopment() || len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case guestBootstrapArg:
		if err := bootstrapGuest(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case sessionKeeperArg:
		reservation := os.NewFile(3, "guest session reservation")
		_, _ = io.Copy(io.Discard, reservation)
		os.Exit(0)
	}
}

func newSessionReservation() (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "keeper endpoint"), os.NewFile(uintptr(fds[1]), "agent endpoint"), nil
}

func inheritedSessionReservation() (*os.File, *os.File) {
	reader := os.NewFile(5, "guest session reservation reader")
	writer := os.NewFile(6, "guest session reservation writer")
	unix.CloseOnExec(5)
	unix.CloseOnExec(6)
	return reader, writer
}

func checkSessionReservation(file *os.File) error {
	return pollSessionReservation(file, unix.POLLIN)
}

func checkReservationEndpoint(file *os.File) error {
	return pollSessionReservation(file, 0)
}

func pollSessionReservation(file *os.File, events int16) error {
	if file == nil {
		return errSessionReservationLost
	}
	conn, err := file.SyscallConn()
	if err != nil {
		return errors.Join(errSessionReservationLost, err)
	}
	var pollErr error
	err = conn.Control(func(fd uintptr) {
		n, err := pollSessionFD(int(fd), events)
		pollErr = err
		if n != 0 {
			pollErr = errSessionReservationLost
		}
	})
	return errors.Join(err, pollErr)
}

func pollSessionFD(fd int, events int16) (int, error) {
	fds := []unix.PollFd{{Fd: int32(fd), Events: events}}
	for {
		n, err := unix.Poll(fds, 0)
		if !errors.Is(err, unix.EINTR) {
			return n, err
		}
	}
}

// The bootstrap sends the descriptor while it still owns the unreaped
// keeper. Taking the descriptor from the startup channel avoids opening a
// numerical PID that may have been reassigned.
func receiveSessionKeeper(endpoint *os.File) (*os.File, error) {
	data := make([]byte, 1)
	control := make([]byte, unix.CmsgSpace(4))
	conn, err := endpoint.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("receive guest session keeper pidfd: %w", err)
	}
	var n int
	var receiveErr error
	err = conn.Control(func(fd uintptr) {
		_, n, _, _, receiveErr = unix.Recvmsg(int(fd), data, control, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	})
	if err := errors.Join(err, receiveErr); err != nil {
		return nil, fmt.Errorf("receive guest session keeper pidfd: %w", err)
	}
	msgs, err := unix.ParseSocketControlMessage(control[:n])
	if err != nil || len(msgs) != 1 {
		return nil, fmt.Errorf("invalid guest session keeper descriptor message: %w", errors.Join(errSessionReservationLost, err))
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		return nil, fmt.Errorf("invalid guest session keeper descriptor: %w", errors.Join(errSessionReservationLost, err))
	}
	return os.NewFile(uintptr(fds[0]), "guest session keeper pidfd"), nil
}

// Bootstrap in the new session, start its keeper, and exec the real helper in
// the same PID and group. The keeper has its own group, so stopping or killing
// the helper's group leaves the reservation in place.
func launchGuestWithReservation(cmd *exec.Cmd, reservation *os.File) (int, error) {
	if reservation == nil {
		return 0, cmd.Start()
	}
	defer reservation.Close()
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	ready, report, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer ready.Close()
	defer report.Close()
	cmd.Args = append([]string{self, guestBootstrapArg, cmd.Path}, cmd.Args...)
	cmd.Path = self
	cmd.ExtraFiles = []*os.File{reservation, report}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	_ = report.Close()
	_ = ready.SetReadDeadline(time.Now().Add(supervisorStartTimeout))
	var keeper int32
	if err := binary.Read(ready, binary.NativeEndian, &keeper); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, fmt.Errorf("start guest session keeper: %w", err)
	}
	return int(keeper), nil
}

func bootstrapGuest() error {
	if len(os.Args) < 4 {
		return errors.New("guest bootstrap requires a helper command")
	}
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	reservation := os.NewFile(3, "guest session reservation")
	report := os.NewFile(4, "guest session keeper report")
	self, err := os.Executable()
	if err != nil {
		return err
	}
	keeper := exec.Command(self, sessionKeeperArg)
	keeper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	keeper.ExtraFiles = []*os.File{reservation}
	if err := keeper.Start(); err != nil {
		return err
	}
	pid := keeper.Process.Pid
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return err
	}
	err = unix.Sendmsg(int(reservation.Fd()), []byte{1}, unix.UnixRights(fd), nil, unix.MSG_NOSIGNAL)
	_ = unix.Close(fd)
	_ = reservation.Close()
	_ = keeper.Process.Release()
	if err != nil {
		return err
	}
	if err := binary.Write(report, binary.NativeEndian, int32(pid)); err != nil {
		return err
	}
	_ = report.Close()
	return unix.Exec(os.Args[2], os.Args[3:], os.Environ())
}
