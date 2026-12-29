// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var errIncompleteProc = errors.New("procfs does not prove complete PID visibility")

func openVisibleProc() (*os.File, error) {
	proc, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	if err := checkProcVisibility(proc); err != nil {
		proc.Close()
		return nil, err
	}
	return proc, nil
}

// PID lookup uses the agent's PID namespace. The listing must use the same
// namespace and must expose the PID of every task, even when procfs withholds
// that task's details. Use the directory descriptor's mount ID so a different
// procfs mount in mountinfo cannot authorize the inventory.
func checkProcVisibility(proc *os.File) error {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(proc.Fd()), &fs); err != nil || fs.Type != unix.PROC_SUPER_MAGIC {
		return errors.Join(errIncompleteProc, err)
	}
	fdinfo, err := readProcFile(proc, "self/fdinfo/"+strconv.FormatUint(uint64(proc.Fd()), 10))
	if err != nil {
		return errors.Join(errIncompleteProc, err)
	}
	mountID := procField(fdinfo, "mnt_id:")
	if mountID == "" {
		return errIncompleteProc
	}
	mounts, err := readProcFile(proc, "self/mountinfo")
	if err != nil {
		return errors.Join(errIncompleteProc, err)
	}
	if err := checkProcMount(mountID, string(mounts)); err != nil {
		return err
	}
	status, err := readProcFile(proc, "self/status")
	if err != nil {
		return errors.Join(errIncompleteProc, err)
	}
	if procField(status, "NSpid:") != strconv.Itoa(os.Getpid()) {
		return fmt.Errorf("%w: procfs uses a different PID namespace", errIncompleteProc)
	}
	return nil
}

func checkProcMount(mountID, mountinfo string) error {
	for line := range strings.SplitSeq(mountinfo, "\n") {
		before, after, ok := strings.Cut(line, " - ")
		pre, post := strings.Fields(before), strings.Fields(after)
		if !ok || len(pre) < 6 || pre[0] != mountID {
			continue
		}
		if len(post) != 3 || post[0] != "proc" || pre[3] != "/" {
			break
		}
		for option := range strings.SplitSeq(post[2], ",") {
			value, isHidePID := strings.CutPrefix(option, "hidepid=")
			if isHidePID && value != "off" && value != "0" && value != "noaccess" && value != "1" {
				return fmt.Errorf("%w: %s can hide live processes", errIncompleteProc, option)
			}
		}
		return nil
	}
	return fmt.Errorf("%w: procfs root mount %s not found", errIncompleteProc, mountID)
}

func procField(data []byte, field string) string {
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if value, ok := bytes.CutPrefix(line, []byte(field)); ok {
			return string(bytes.TrimSpace(value))
		}
	}
	return ""
}

func readProcFile(proc *os.File, path string) ([]byte, error) {
	fd, err := unix.Openat(int(proc.Fd()), path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	return io.ReadAll(file)
}
