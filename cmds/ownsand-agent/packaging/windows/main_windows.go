// SPDX-License-Identifier: FSL-1.1-ALv2

// Command windows installs, repairs or removes the OwnSand system service.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/protectedacl"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/cmds/ownsand-agent/packaging"
)

// MessageBoxW button identifiers from winuser.h.
const (
	buttonYes = 6
	buttonNo  = 7
)

var (
	agent           []byte
	notices         map[string][]byte
	canceled        = errors.New("setup canceled")
	errNotInstalled = errors.New("The OwnSand service is not installed")
	errSetupRunning = errors.New("another installation may be running")
)

func message(text string, flags uint32) (int32, error) {
	body, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return 0, err
	}
	title, _ := windows.UTF16PtrFromString("OwnSand Setup")
	return windows.MessageBox(0, body, title, flags)
}

func main() {
	if err := run(); err != nil {
		if errors.Is(err, canceled) || errors.Is(err, windows.ERROR_CANCELLED) {
			os.Exit(1223)
		}
		_, _ = message(err.Error(), windows.MB_ICONERROR)
		os.Exit(1)
	}
}

func run() error {
	if len(agent) == 0 {
		return errors.New("Use the signed OwnSand installer for your computer")
	}
	var action string
	switch {
	case len(os.Args) == 1:
		choice, err := message("Install or repair OwnSand? Choose No to remove it instead.", windows.MB_YESNOCANCEL|windows.MB_ICONQUESTION)
		if err != nil {
			return err
		}
		switch choice {
		case buttonYes:
			action = "--install"
		case buttonNo:
			action = "--uninstall"
		default:
			return canceled
		}
	case len(os.Args) == 2 && (os.Args[1] == "--install" || os.Args[1] == "--uninstall"):
		action = os.Args[1]
	default:
		return errors.New("Choose --install or --uninstall")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return elevate(action)
	}
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return err
	}
	if process != 0 {
		return errors.New("Use the OwnSand installer that matches your processor architecture")
	}
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return err
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return err
	}
	mgr, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer mgr.Disconnect()
	s := &setup{manager: mgr, dir: filepath.Join(programFiles, "OwnSand Agent"), state: filepath.Join(data, service.Name), env: []string{"SystemRoot=" + root, "ProgramData=" + data}}
	remove := action == "--uninstall"
	if remove {
		if err := s.checkRemovalTarget(); err != nil {
			return err
		}
	}
	if err := service.CreateLauncherDirectory(s.dir); err != nil {
		return err
	}
	const lockACL = "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)"
	permissions, err := windows.SecurityDescriptorFromString(lockACL)
	if err != nil {
		return err
	}
	lock, err := acquireSetupLock(s.dir, permissions)
	if err != nil {
		return err
	}
	err = s.runLocked(lock, remove)
	if remove {
		leftovers, finishErr := finishRemoval(lock, err)
		if finishErr == nil && len(leftovers) > 0 {
			_, _ = message(leftoverScratchMessage(leftovers), windows.MB_OK|windows.MB_ICONINFORMATION)
		}
		return finishErr
	}
	return errors.Join(err, releaseSetupLock(lock))
}

func acquireSetupLock(dir string, permissions *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	path := filepath.Join(dir, service.InstallerLockName)
	name, err := windows.UTF16PtrFromString(store.Win32StatePath(path))
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: permissions,
	}
	// Keep the same file in place while any setup holds a handle to it.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &attributes, windows.OPEN_ALWAYS,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open setup lock", Path: path, Err: err}
	}
	if err := verifySetupLock(handle, permissions); err != nil {
		return nil, errors.Join(err, windows.CloseHandle(handle))
	}
	lock := os.NewFile(uintptr(handle), path)
	locked, err := lockfile.TryLock(lock, lockfile.Exclusive)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	if !locked {
		return nil, errors.Join(errSetupRunning, lock.Close())
	}
	return lock, nil
}

func verifySetupLock(handle windows.Handle, permissions *windows.SECURITY_DESCRIPTOR) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || info.NumberOfLinks != 1 {
		return errors.New("the installer lock must be a regular file with one link")
	}
	// CreateFile applies the security descriptor only when it creates a file.
	actual, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if !protectedacl.Matches(actual, permissions) {
		return errors.New("the installer lock must be owned by Administrators and grant access only to SYSTEM and Administrators")
	}
	return nil
}

func releaseSetupLock(lock *os.File) error {
	return errors.Join(lockfile.Unlock(lock), lock.Close())
}

type setupRemovalState byte

const (
	removalUnconfirmed setupRemovalState = iota
	removalComplete
)

func writeRemovalState(lock *os.File, state setupRemovalState) error {
	_, err := lock.WriteAt([]byte{byte(state)}, 0)
	return err
}

func finishRemoval(lock *os.File, setupErr error) ([]string, error) {
	if setupErr == nil {
		if err := writeRemovalState(lock, removalComplete); err != nil {
			return nil, errors.Join(err, releaseSetupLock(lock))
		}
		return removeLauncherDirectory(lock)
	}
	if !errors.Is(setupErr, errNotInstalled) {
		return nil, errors.Join(setupErr, releaseSetupLock(lock))
	}
	// An earlier removal may have finished service and package cleanup but
	// failed to delete the lock. Verify the remainder while holding that lock.
	onlyLock, err := launcherContainsOnlyLock(lock)
	if err != nil || !onlyLock {
		return nil, errors.Join(setupErr, err, releaseSetupLock(lock))
	}
	var state [2]byte
	n, err := lock.ReadAt(state[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.Join(setupErr, err, releaseSetupLock(lock))
	}
	leftovers, removeErr := removeLauncherDirectory(lock)
	if n == 1 && setupRemovalState(state[0]) == removalComplete {
		return leftovers, removeErr
	}
	return leftovers, errors.Join(setupErr, removeErr)
}

func launcherContainsOnlyLock(lock *os.File) (bool, error) {
	entries, err := os.ReadDir(filepath.Dir(lock.Name()))
	if err != nil || len(entries) != 1 || !strings.EqualFold(entries[0].Name(), service.InstallerLockName) {
		return false, err
	}
	entry, err := entries[0].Info()
	if err != nil || !entry.Mode().IsRegular() {
		return false, err
	}
	lockedFile, err := lock.Stat()
	if err != nil {
		return false, err
	}
	return os.SameFile(entry, lockedFile), nil
}

// setupScratchRemovalRetry bounds how long confirmed removal retries a
// sharing violation while it removes a setup scratch directory.
const setupScratchRemovalRetry = 10 * time.Second

func removeSetupScratchDirectories(dir string, retryWait time.Duration, logger *slog.Logger) []string {
	return packaging.RemoveSetupScratchDirectories(dir, retryWait, func(err error) bool {
		return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	}, logger)
}

func leftoverScratchMessage(leftovers []string) string {
	if len(leftovers) == 1 {
		return fmt.Sprintf("OwnSand was removed, but setup could not delete the leftover folder %s. Delete it after you close the programs that use it.", leftovers[0])
	}
	return "OwnSand was removed, but setup could not delete these leftover folders:\n" + strings.Join(leftovers, "\n") + "\nDelete them after you close the programs that use them."
}

// onlySetupScratchDirectories reports whether the launcher directory holds
// only the setup scratch directories in leftovers.
func onlySetupScratchDirectories(dir string, leftovers []string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return false
	}
	remaining := make(map[string]struct{}, len(leftovers))
	for _, path := range leftovers {
		remaining[filepath.Base(path)] = struct{}{}
	}
	for _, entry := range entries {
		if _, ok := remaining[entry.Name()]; !ok || !entry.Type().IsDir() {
			return false
		}
	}
	return true
}

func removeLauncherDirectory(lock *os.File) ([]string, error) {
	return removeLauncherDirectoryWithRetry(lock, setupScratchRemovalRetry)
}

func removeLauncherDirectoryWithRetry(lock *os.File, retryWait time.Duration) ([]string, error) {
	return removeLauncherDirectoryWithCleanup(lock, func(dir string) []string {
		return removeSetupScratchDirectories(dir, retryWait, nil)
	})
}

func removeLauncherDirectoryWithCleanup(lock *os.File, cleanup func(string) []string) ([]string, error) {
	dir := filepath.Dir(lock.Name())
	// Remove stale setup scratch directories while setup still holds the
	// lock. Another setup cannot acquire the lock and create its own scratch
	// directory during the scan. Retry a sharing violation for a bounded time
	// and finish successfully when only scratch directories remain.
	leftovers := cleanup(dir)
	if err := releaseSetupLock(lock); err != nil {
		return nil, err
	}
	// The lock handle does not share delete access. If another setup opens
	// the file after release, leave its lock and directory in place.
	if err := os.Remove(lock.Name()); errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, fmt.Errorf("%w: %w", errSetupRunning, err)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	removeErr := os.Remove(dir)
	if removeErr == nil || errors.Is(removeErr, fs.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(removeErr, fs.ErrExist) && onlySetupScratchDirectories(dir, leftovers) {
		return leftovers, nil
	}
	return nil, removeErr
}

func (s *setup) checkRemovalTarget() error {
	if _, err := os.Lstat(s.dir); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// With no launcher directory, check whether a service needs removal before
	// creating one. Inspect the service configuration only after taking the lock.
	serv, err := s.manager.OpenService(service.Name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return errNotInstalled
	}
	if err != nil {
		return err
	}
	return serv.Close()
}

func (s *setup) runLocked(lock *os.File, remove bool) error {
	if err := s.inspect(); err != nil {
		return err
	}
	if s.existing != nil {
		defer s.existing.Close()
	}
	// Remove the setup scratch directories that an interrupted setup left
	// before creating a new scratch directory. A failed removal is logged and
	// does not stop setup.
	_ = removeSetupScratchDirectories(s.dir, 0, nil)
	if remove && s.existing == nil {
		return errNotInstalled
	}
	// A setup that acts on the installation supersedes earlier removal state.
	if err := writeRemovalState(lock, removalUnconfirmed); err != nil {
		return err
	}
	// Extract only the signed setup's embedded agent to a private location.
	// A prior installation may have a missing executable.
	scratch, err := os.MkdirTemp(s.dir, "setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	s.helper = filepath.Join(scratch, "ownsand-agent.exe")
	if err := os.WriteFile(s.helper, agent, 0700); err != nil {
		return err
	}
	if remove {
		// The deferred cleanup removes this scratch directory. finishRemoval
		// retries a sharing violation after the service is deleted.
		return s.remove()
	}
	return s.install()
}

type setup struct {
	manager            *mgr.Mgr
	existing           *mgr.Service
	dir, state, helper string
	env                []string
}

func isLauncherCommand(args []string, dir string) bool {
	return len(args) == 4 && strings.EqualFold(args[0], filepath.Join(dir, "ownsand-service.exe")) &&
		slices.Equal(args[1:], []string{"service", "launch", "run"})
}

func (s *setup) inspect() error {
	serv, err := s.manager.OpenService(service.Name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if s.existing == nil {
			_ = serv.Close()
		}
	}()
	cfg, err := serv.Config()
	if err != nil {
		return err
	}
	args, err := windows.DecomposeCommandLine(cfg.BinaryPathName)
	if err != nil {
		return err
	}
	if !isLauncherCommand(args, s.dir) {
		return errors.New("Unsupported OwnSand service command. Check the registered service before you repair OwnSand")
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, service.WindowsServiceRegistryKey, registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	entries, _, err := k.GetStringsValue(service.WindowsEnvironmentValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, config.EnvStateDir) {
			if !filepath.IsAbs(value) {
				return errors.New("The agent state directory must be an absolute path")
			}
			s.state = value
		}
	}
	s.existing = serv
	return nil
}

func (s *setup) command(path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = s.dir
	cmd.Env = s.env
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("OwnSand %s failed: %w", args[0], err)
	}
	return out, nil
}

func desktopSID() (string, error) {
	// Use the interactive desktop shell, since a different administrator can
	// supply credentials at the UAC prompt.
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(windows.GetShellWindow(), &pid); err != nil {
		return "", err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

func (s *setup) stop() (bool, error) {
	if s.existing == nil {
		return false, nil
	}
	status, err := s.existing.Query()
	if err != nil {
		return false, err
	}
	if status.State == svc.Stopped {
		return false, nil
	}
	if status.State != svc.StopPending {
		if _, err := s.existing.Control(svc.Stop); err != nil {
			return false, err
		}
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		status, err = s.existing.Query()
		if err != nil {
			return true, err
		}
		if status.State == svc.Stopped {
			return true, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false, errors.New("OwnSand is still stopping. Retry after the service stops")
}

func (s *setup) checkVersion(st *store.Store) error {
	var versions []string
	// Only execute the protected launcher payload, never a service path
	// chosen by an operator. Recover sees a just-published self-update.
	payload, err := (service.Payloads{Dir: s.dir, Write: store.WriteFileAtomic}).Recover()
	if err == nil {
		b, err := s.command(payload.Path, "version")
		if err == nil {
			versions = append(versions, strings.TrimSpace(string(b)))
		}
	}
	return packaging.CheckVersion(st, version.Version, s.existing != nil, versions...)
}

func (s *setup) install() (err error) {
	saved := filepath.Join(s.dir, service.PackageStateDirName)
	if s.existing == nil {
		// Recreate a missing service with the same enrollment, including
		// a custom state directory from an adopted CLI installation.
		data, err := os.ReadFile(saved)
		if err == nil {
			if !filepath.IsAbs(string(data)) {
				return errors.New("Invalid saved OwnSand state directory")
			}
			s.state = string(data)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	st, err := store.Open(s.state)
	if err != nil {
		return err
	}
	// Reject a stale repair before disturbing any live work.
	if err := packaging.CheckVersion(st, version.Version, false); err != nil {
		return err
	}
	if s.existing != nil {
		status, err := s.existing.Query()
		grant, grantErr := os.Lstat(st.Path("desktop-owner"))
		if err == nil && status.State == svc.Running && grantErr == nil && grant.Mode().IsRegular() && grant.Size() > 0 && (service.Payloads{Dir: s.dir}).Matches(agent) {
			return nil
		}
	}
	sid, err := desktopSID()
	if err != nil {
		return err
	}
	var wasRunning bool
	defer packaging.RestartAfterSetupError(&err, &wasRunning, func() error {
		return s.existing.Start()
	})
	wasRunning, err = s.stop()
	if err != nil {
		return err
	}
	if err := s.checkVersion(st); err != nil {
		return err
	}
	if _, err := os.Lstat(st.Path("desktop-owner")); errors.Is(err, fs.ErrNotExist) {
		if err := store.WriteFileAtomic(st.Path("desktop-owner"), []byte(sid+"\n"), 0600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := store.WriteFileAtomic(st.Path("package-version"), []byte(version.Version+"\n"), 0600); err != nil {
		return err
	}
	if err := store.WriteFileAtomic(saved, []byte(s.state), 0600); err != nil {
		return err
	}
	for name, data := range notices {
		if err := store.WriteFileAtomic(filepath.Join(s.dir, name), data, 0600); err != nil {
			return err
		}
	}
	if s.existing == nil {
		if _, err := s.command(s.helper, "service", "install", "--state-dir", s.state); err != nil {
			return err
		}
		registered, err := s.manager.OpenService(service.Name)
		if err != nil {
			return err
		}
		defer registered.Close()
		return registered.Start()
	}
	if err := (service.Payloads{Dir: s.dir, Write: store.WriteFileAtomic}).Initialize(agent); err != nil {
		return err
	}
	if err := store.WriteFileAtomic(filepath.Join(s.dir, "ownsand-service.exe"), agent, 0700); err != nil {
		return err
	}
	return s.existing.Start()
}

func (s *setup) impact() ([]byte, error) {
	return s.command(s.helper, "impact", "--state-dir", s.state)
}

func (s *setup) remove() (err error) {
	before, err := s.impact()
	if err != nil {
		return err
	}
	var impact struct {
		Sandboxes int      `json:"sandboxes"`
		IDs       []string `json:"sandbox_ids"`
		Images    int      `json:"images"`
		Snapshots int      `json:"snapshots"`
	}
	if err := json.Unmarshal(before, &impact); err != nil {
		return err
	}
	text := fmt.Sprintf("Stop and remove %d sandboxes (%s), %d snapshots, %d images and the device key? All local data in %s will be deleted.", impact.Sandboxes, strings.Join(impact.IDs, ", "), impact.Snapshots, impact.Images, s.state)
	choice, err := message(text, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING)
	if err != nil {
		return err
	}
	if choice != buttonYes {
		return canceled
	}
	var wasRunning bool
	defer packaging.RestartAfterSetupError(&err, &wasRunning, func() error {
		return s.existing.Start()
	})
	wasRunning, err = s.stop()
	if err != nil {
		return err
	}
	after, err := s.impact()
	if err != nil {
		return err
	}
	if !bytes.Equal(before, after) {
		return errors.New("The local data changed after you confirmed, so nothing was removed. Remove OwnSand again to review it")
	}
	if _, err := s.command(s.helper, "reset", "--state-dir", s.state, "--yes"); err != nil {
		return err
	}
	wasRunning = false
	if err := s.existing.Delete(); err != nil {
		return err
	}
	noticeNames := make([]string, 0, len(notices))
	for name := range notices {
		noticeNames = append(noticeNames, name)
	}
	return service.RemoveSetupFiles(s.dir, noticeNames)
}
