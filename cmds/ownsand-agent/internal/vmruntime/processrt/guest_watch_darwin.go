// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// configureGuestHelper adjusts the helper command in the supervisor. macOS has
// no parent-death signal, so there is nothing to add.
func configureGuestHelper(*exec.Cmd) {}

func (c guestCleanup) recoverSession(ctx context.Context, id identifiedProcess, _ *os.File, _ int) error {
	return c.killSession(ctx, id.pid)
}

func newSessionReservation() (*os.File, *os.File, error) { return nil, nil, nil }

func newSupervisorLifecycle() (*os.File, *os.File, error) { return nil, nil, nil }

func initializeSupervisorCleanup(*guestCleanup) {}

func notifySupervisorCleanup(*os.File) {}

func supervisorCleanupStarted(*os.File) bool { return false }

func waitSupervisorRetry(*os.File) bool { return false }

func (guestCleanup) startOrphanReaper(int) func() { return func() {} }

func (guestCleanup) reapFinishedOrphans() {}

func inheritedSessionReservation() (*os.File, *os.File) { return nil, nil }

func checkSessionReservation(*os.File) error { return errors.ErrUnsupported }

func checkReservationEndpoint(*os.File) error { return errors.ErrUnsupported }

func receiveSessionKeeper(*os.File) (*os.File, error) { return nil, errors.ErrUnsupported }

func configureWorkerOwnership(*helperProcess, supervisorReply) {}

func signalReservedSessionWorkers(context.Context, []process, int, []int) error {
	return errors.ErrUnsupported
}

func (guestCleanup) killReservedSession(context.Context, int, int) error {
	return errors.ErrUnsupported
}

func launchGuestWithReservation(cmd *exec.Cmd, _ *os.File) (int, error) {
	return 0, cmd.Start()
}

type kqueueWatch struct {
	queue   int
	control *os.File
}

// watchGuest watches the control pipe and the helper with kqueue. NOTE_EXIT
// reports the helper exit without reaping it.
func watchGuest(control *os.File, helperPID int) (guestWatch, error) {
	queue, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(queue)
	var changes [2]unix.Kevent_t
	unix.SetKevent(&changes[0], int(control.Fd()), unix.EVFILT_READ, unix.EV_ADD)
	unix.SetKevent(&changes[1], helperPID, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	changes[1].Fflags = unix.NOTE_EXIT
	if _, err := unix.Kevent(queue, changes[:], nil, nil); err != nil {
		unix.Close(queue)
		return nil, err
	}
	return &kqueueWatch{queue: queue, control: control}, nil
}

func (w *kqueueWatch) next() (guestEvent, error) {
	var events [1]unix.Kevent_t
	for {
		_, err := unix.Kevent(w.queue, nil, events[:], nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		event := events[0]
		switch {
		case event.Filter == unix.EVFILT_PROC:
			return guestHelperExited, nil
		case event.Flags&unix.EV_EOF != 0:
			return guestControlClosed, nil
		}
		return guestControlReadable, nil
	}
}

func (w *kqueueWatch) close() { unix.Close(w.queue) }
