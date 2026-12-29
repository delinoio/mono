// SPDX-License-Identifier: FSL-1.1-ALv2

// Command windows installs, repairs or removes the OwnSand system service.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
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
	agent    []byte
	notices  map[string][]byte
	canceled = errors.New("setup canceled")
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
	name, _ := windows.UTF16PtrFromString(`Global\Delino.OwnSand.Setup`)
	lock, err := windows.CreateMutex(nil, false, name)
	if lock != 0 {
		defer windows.CloseHandle(lock)
	}
	if err != nil {
		return fmt.Errorf("another installation may be running: %w", err)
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
	if err := s.inspect(); err != nil {
		return err
	}
	if s.existing != nil {
		defer s.existing.Close()
	}
	remove := action == "--uninstall"
	if remove && s.existing == nil {
		return errors.New("The OwnSand service is not installed")
	}
	if err := service.CreateLauncherDirectory(s.dir); err != nil {
		return err
	}
	// Extract only the signed setup's embedded agent to a private location.
	// A prior installation may have a missing executable or use an older CLI.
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
		if err := s.remove(); err != nil {
			return err
		}
		if err := os.RemoveAll(scratch); err != nil {
			return err
		}
		return os.Remove(s.dir)
	}
	return s.install()
}

type setup struct {
	manager            *mgr.Mgr
	existing           *mgr.Service
	dir, state, helper string
	env                []string
	legacy             bool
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
	switch {
	case len(args) == 2 && args[1] == "run":
		s.legacy = true
	case len(args) == 4 && strings.EqualFold(args[0], filepath.Join(s.dir, "ownsand-service.exe")) && slices.Equal(args[1:], []string{"service", "launch", "run"}):
	default:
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
	if !s.legacy {
		payload, err := (service.Payloads{Dir: s.dir, Write: store.WriteFileAtomic}).Recover()
		if err == nil {
			b, err := s.command(payload.Path, "version")
			if err == nil {
				versions = append(versions, strings.TrimSpace(string(b)))
			}
		}
	}
	return packaging.CheckVersion(st, version.Version, s.existing != nil, versions...)
}

func (s *setup) install() (err error) {
	saved := filepath.Join(s.dir, "package-state-dir")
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
	if s.existing != nil && !s.legacy {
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
	if s.legacy {
		if _, err := s.command(s.helper, "service", "migrate"); err != nil {
			return err
		}
	} else {
		if err := (service.Payloads{Dir: s.dir, Write: store.WriteFileAtomic}).Initialize(agent); err != nil {
			return err
		}
		if err := store.WriteFileAtomic(filepath.Join(s.dir, "ownsand-service.exe"), agent, 0700); err != nil {
			return err
		}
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
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		// The private launcher directory holds only service payloads and setup files.
		if entry.Type().IsRegular() && (name == "package-state-dir" || service.IsServiceFile(name) || notices[name] != nil) {
			if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}
