// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
)

type fakeDiskAttachment struct {
	detachFunc func(context.Context, bool) error
	closeFunc  func()
}

func (disk fakeDiskAttachment) detach(ctx context.Context, force bool) error {
	return disk.detachFunc(ctx, force)
}

func (disk fakeDiskAttachment) Close() error {
	if disk.closeFunc != nil {
		disk.closeFunc()
	}
	return nil
}

// Keep the command record used by the existing cleanup fixtures. These
// commands go only to the test's fake runner.
func openFakeDiskAttachment(run hostRunner, whole string) (openDiskAttachment, error) {
	return fakeDiskAttachment{detachFunc: func(ctx context.Context, force bool) error {
		args := []string{"detach"}
		if force {
			args = append(args, "-force")
		}
		_, err := run(ctx, hdiutilPath, append(args, "/dev/"+whole)...)
		return err
	}}, nil
}

const attachPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>system-entities</key>
	<array>
		<dict>
			<key>content-hint</key>
			<string>GUID_partition_scheme</string>
			<key>dev-entry</key>
			<string>/dev/disk4</string>
			<key>potentially-mountable</key>
			<false/>
			<key>unmapped-content-hint</key>
			<string>GUID_partition_scheme</string>
		</dict>
		<dict>
			<key>content-hint</key>
			<string>C12A7328-F81F-11D2-BA4B-00A0C93EC93B</string>
			<key>dev-entry</key>
			<string>/dev/disk4s1</string>
			<key>potentially-mountable</key>
			<true/>
		</dict>
		<dict>
			<key>content-hint</key>
			<string>7C3457EF-0000-11AA-AA11-00306543ECAC</string>
			<key>dev-entry</key>
			<string>/dev/disk4s2</string>
		</dict>
	</array>
</dict>
</plist>
`

const attachPlistSlicesFirst = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>system-entities</key>
	<array>
		<dict>
			<key>content-hint</key>
			<string>C12A7328-F81F-11D2-BA4B-00A0C93EC93B</string>
			<key>dev-entry</key>
			<string>/dev/disk4s1</string>
		</dict>
		<dict>
			<key>content-hint</key>
			<string>7C3457EF-0000-11AA-AA11-00306543ECAC</string>
			<key>dev-entry</key>
			<string>/dev/disk4s2</string>
		</dict>
		<dict>
			<key>content-hint</key>
			<string>GUID_partition_scheme</string>
			<key>dev-entry</key>
			<string>/dev/disk4</string>
		</dict>
	</array>
</dict>
</plist>
`

const attachPlistNoGUID = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>system-entities</key>
	<array>
		<dict>
			<key>content-hint</key>
			<string>Apple_partition_scheme</string>
			<key>dev-entry</key>
			<string>/dev/disk7</string>
		</dict>
		<dict>
			<key>content-hint</key>
			<string>Apple_HFS</string>
			<key>dev-entry</key>
			<string>/dev/disk7s2</string>
		</dict>
	</array>
</dict>
</plist>
`

func TestAttachedWholeDisk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, out, whole string
		guid             bool
	}{
		{"guid entity", attachPlist, "disk4", true},
		{"guid entity after its slices", attachPlistSlicesFirst, "disk4", true},
		{"guid entity with a slice suffix", strings.Replace(attachPlist, "/dev/disk4<", "/dev/disk4s9<", 1), "disk4", true},
		{"no guid entity", attachPlistNoGUID, "disk7", false},
		{"truncated plist", attachPlist[:strings.Index(attachPlist, "</array>")], "disk4", true},
		{"not a plist", "attached /dev/disk12s1\n", "disk12", false},
		{"no device", "<plist><dict></dict></plist>", "", false},
		{"empty", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			whole, guid := attachedWholeDisk([]byte(tc.out))
			if whole != tc.whole || guid != tc.guid {
				t.Fatalf("attachedWholeDisk = %q %v, want %q %v", whole, guid, tc.whole, tc.guid)
			}
		})
	}
}

// disk4EntryEnd follows the complete dev-entry value inside the first entity.
var disk4EntryEnd = strings.Index(attachPlist, "/dev/disk4</string>") + len("/dev/disk4</string>")

func diskInfoPlist(image, dev string) string {
	return diskInfoPlistEntries(diskInfoPlistEntry(image, dev))
}

func diskInfoPlistEntries(entries ...string) string {
	return `<plist version="1.0"><dict><key>images</key><array>` + strings.Join(entries, "") + `</array></dict></plist>`
}

func diskInfoPlistEntry(image, dev string) string {
	var path strings.Builder
	_ = xml.EscapeText(&path, []byte(image))
	return `<dict>
	<key>system-entities</key><array><dict><key>dev-entry</key><string>` + dev + `</string></dict></array>
	<key>image-path</key><string>` + path.String() + `</string>
	</dict>`
}

// fakeHdiutil is a hostRunner that records every call. The attach call
// returns attachOut and attachErr; a detach call fails for each error in
// detachErrs in turn.
type fakeHdiutil struct {
	attachOut  string
	attachErr  error
	detachErrs []error
	// disk is the staged image that the inventory lists; the info call reports
	// it on the attached whole disk unless infos supplies the next answer.
	disk      string
	infos     []fakeInfo
	calls     [][]string
	ctxErrs   []error // ctx.Err() of each call when the call starts
	deadlines []time.Time
	// detachDelay is how long a failing normal detach runs before it returns.
	// It consumes part of that attempt's budget, so a forced attempt that
	// reuses the first deadline is distinguishable from one with a fresh budget.
	detachDelay time.Duration
}

// fakeInfo is one scripted answer of `hdiutil info -plist`.
type fakeInfo struct {
	out string
	err error
}

// stagedDisk creates an empty staged disk file, which the inventory lookup inspects.
func stagedDisk(t *testing.T) string {
	t.Helper()
	disk := filepath.Join(t.TempDir(), images.MacOSDisk)
	if err := os.WriteFile(disk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return disk
}

func (f *fakeHdiutil) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	deadline, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, deadline)
	if args[0] == "attach" {
		return []byte(f.attachOut), f.attachErr
	}
	if args[0] == "info" {
		if len(f.infos) > 0 {
			next := f.infos[0]
			f.infos = f.infos[1:]
			return []byte(next.out), next.err
		}
		whole, _ := attachedWholeDisk([]byte(f.attachOut))
		return []byte(diskInfoPlist(f.disk, "/dev/"+whole)), nil
	}
	if len(f.detachErrs) > 0 {
		err := f.detachErrs[0]
		f.detachErrs = f.detachErrs[1:]
		if err != nil && f.detachDelay > 0 {
			time.Sleep(f.detachDelay)
		}
		return nil, err
	}
	return nil, nil
}

// commands lists the host tool calls after the attach, as hdiutil arguments.
func (f *fakeHdiutil) commands() [][]string {
	var out [][]string
	for _, c := range f.calls[1:] {
		out = append(out, c[1:])
	}
	return out
}

func (f *fakeHdiutil) detaches() [][]string {
	var out [][]string
	for _, c := range f.calls {
		if c[1] == "detach" {
			out = append(out, c[1:])
		}
	}
	return out
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestWithAttachedDiskDetachesAfterUse(t *testing.T) {
	t.Parallel()
	useErr := errors.New("convert the volume list: plutil exited")
	normalErr := errors.New("resource busy")
	forceErr := errors.New("still busy")
	for _, tc := range []struct {
		name       string
		out        string
		use        error
		detachErrs []error
		wantErr    error
		wantForce  bool
		wantDetach [][]string
		wantUsed   []string // callback arguments: the whole-disk identifier, without /dev/
	}{
		{name: "happy path", out: attachPlist, wantUsed: []string{"disk4"}, wantDetach: [][]string{{"detach", "/dev/disk4"}}},
		{name: "later step fails", out: attachPlist, use: useErr, wantErr: useErr, wantUsed: []string{"disk4"}, wantDetach: [][]string{{"detach", "/dev/disk4"}}},
		{name: "no GUID entity", out: attachPlistNoGUID, wantErr: errNoGUIDPartitionTable, wantDetach: [][]string{{"detach", "/dev/disk7"}}},
		{name: "malformed plist without a GUID entity", out: "<plist><dict>/dev/disk9s1", wantErr: errNoGUIDPartitionTable, wantDetach: [][]string{{"detach", "/dev/disk9"}}},
		{
			name: "detach fails then forced detach succeeds", out: attachPlist, wantUsed: []string{"disk4"},
			detachErrs: []error{errors.New("resource busy")},
			wantDetach: [][]string{{"detach", "/dev/disk4"}, {"detach", "-force", "/dev/disk4"}},
		},
		{
			name: "forced detach fails after a successful use", out: attachPlist, wantUsed: []string{"disk4"},
			detachErrs: []error{normalErr, forceErr},
			wantErr:    forceErr,
			wantForce:  true,
			wantDetach: [][]string{{"detach", "/dev/disk4"}, {"detach", "-force", "/dev/disk4"}},
		},
		{
			name: "forced detach fails but the original error stays", out: attachPlist, use: useErr, wantUsed: []string{"disk4"},
			detachErrs: []error{normalErr, forceErr},
			wantErr:    useErr,
			wantForce:  true,
			wantDetach: [][]string{{"detach", "/dev/disk4"}, {"detach", "-force", "/dev/disk4"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disk := stagedDisk(t)
			f := &fakeHdiutil{attachOut: tc.out, detachErrs: tc.detachErrs, disk: disk}
			var used []string
			err := withAttachedDisk(context.Background(), f.run, openFakeDiskAttachment, disk, discardLogger(), func(whole string) error {
				used = append(used, whole)
				return tc.use
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if errors.Is(err, errDiskDetachUnconfirmed) != tc.wantForce || errors.Is(err, forceErr) != tc.wantForce {
				t.Fatalf("error = %v, want forced detach failure = %v", err, tc.wantForce)
			}
			// The returned error keeps both attempt errors, not only the forced one.
			if errors.Is(err, normalErr) != tc.wantForce {
				t.Fatalf("error = %v, want normal detach failure retained = %v", err, tc.wantForce)
			}
			if got := f.detaches(); !reflect.DeepEqual(got, tc.wantDetach) {
				t.Fatalf("detach calls = %v, want %v", got, tc.wantDetach)
			}
			if !reflect.DeepEqual(used, tc.wantUsed) {
				t.Fatalf("use called with %q, want %q", used, tc.wantUsed)
			}
			if len(f.calls) == 0 {
				t.Fatal("missing attach call")
			}
			wantAttach := []string{"/usr/bin/hdiutil", "attach", "-imagekey", "diskimage-class=CRawDiskImage", "-nomount", "-plist", disk}
			if got := f.calls[0]; !reflect.DeepEqual(got, wantAttach) {
				t.Fatalf("attach call = %q, want %q", got, wantAttach)
			}
		})
	}
}

func TestWithAttachedDiskNoDetachWithoutAttach(t *testing.T) {
	t.Parallel()
	attachErr := errors.New("hdiutil: attach failed")
	f := &fakeHdiutil{attachErr: attachErr}
	err := withAttachedDisk(context.Background(), f.run, openFakeDiskAttachment, "/build/disk.img", discardLogger(), func(string) error {
		t.Fatal("use called after a failed attach")
		return nil
	})
	if !errors.Is(err, attachErr) || len(f.detaches()) != 0 {
		t.Fatalf("err = %v, detaches = %v", err, f.detaches())
	}
}

func TestWithAttachedDiskRecoversMissingDevice(t *testing.T) {
	t.Parallel()
	const dev = "/dev/disk4"
	const otherDev = "/dev/disk5"
	const outputErr = "imagebuild: the attach output of the guest disk names no device"
	build := t.TempDir()
	disk := filepath.Join(build, images.MacOSDisk)
	if err := os.WriteFile(disk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	otherDisk := filepath.Join(t.TempDir(), images.MacOSDisk)
	if err := os.WriteFile(otherDisk, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	matched := diskInfoPlist(disk, dev)
	alternatePath := build + string(os.PathSeparator) + "." + string(os.PathSeparator) + images.MacOSDisk
	withAnotherImage := func(image, device string) string {
		return diskInfoPlistEntries(diskInfoPlistEntry(disk, dev), diskInfoPlistEntry(image, device))
	}
	multipleDevices := strings.Replace(matched, "</dict></array>", "</dict><dict><key>dev-entry</key><string>"+otherDev+"</string></dict></array>", 1)
	empty := "<plist><dict><key>images</key><array/></dict></plist>"
	info := []string{"info", "-plist"}
	detach := []string{"detach", dev}
	force := []string{"detach", "-force", dev}
	busy := errors.New("device busy")
	for _, tc := range []struct {
		name, inventory, retry string
		infoErr, detachErr     error
		wantCalls              [][]string
		wantDiagnostic         string
	}{
		{name: "unique device", inventory: withAnotherImage(otherDisk, otherDev), wantCalls: [][]string{info, info, detach}},
		{name: "alternate path to staged image", inventory: diskInfoPlist(alternatePath, dev), wantCalls: [][]string{info, info, detach}},
		{name: "confirmed forced retry", inventory: matched, retry: matched, detachErr: busy, wantCalls: [][]string{info, info, detach, info, force}},
		{name: "device reassigned before forced retry", inventory: matched, retry: diskInfoPlistEntries(diskInfoPlistEntry(otherDisk, dev), diskInfoPlistEntry(disk, otherDev)), detachErr: busy, wantCalls: [][]string{info, info, detach, info}, wantDiagnostic: "device busy"},
		{name: "absent image", inventory: empty, wantCalls: [][]string{info}, wantDiagnostic: "does not list the staged image"},
		{name: "unrelated attachment only", inventory: diskInfoPlist(otherDisk, dev), wantCalls: [][]string{info}, wantDiagnostic: "does not list the staged image"},
		{name: "partition only", inventory: diskInfoPlist(disk, dev+"s1"), wantCalls: [][]string{info}, wantDiagnostic: "names no whole-disk device"},
		{name: "multiple records for the same image", inventory: withAnotherImage(disk, otherDev), wantCalls: [][]string{info}, wantDiagnostic: "lists the staged image more than once"},
		{name: "duplicate image through alternate path", inventory: withAnotherImage(alternatePath, otherDev), wantCalls: [][]string{info}, wantDiagnostic: "lists the staged image more than once"},
		{name: "multiple devices for the same image", inventory: multipleDevices, wantCalls: [][]string{info}, wantDiagnostic: "lists multiple whole-disk entries"},
		{name: "duplicate device across images", inventory: withAnotherImage(otherDisk, dev), wantCalls: [][]string{info}, wantDiagnostic: "another image"},
		{name: "partition attributed to another image", inventory: withAnotherImage(otherDisk, dev+"s1"), wantCalls: [][]string{info}, wantDiagnostic: "another image"},
		{name: "invalid device in another record", inventory: withAnotherImage(otherDisk, "/dev/disk5broken"), wantCalls: [][]string{info}, wantDiagnostic: "invalid device entry"},
		{name: "relative image path in another record", inventory: withAnotherImage("relative.img", otherDev), wantCalls: [][]string{info}, wantDiagnostic: "invalid image path"},
		{name: "missing system entities in another record", inventory: diskInfoPlistEntries(strings.Replace(diskInfoPlistEntry(otherDisk, otherDev), "<key>system-entities</key>", "<key>other</key>", 1), diskInfoPlistEntry(disk, dev)), wantCalls: [][]string{info}, wantDiagnostic: "no system entities array"},
		{name: "inventory command fails", inventory: matched, infoErr: errors.New("info failed"), wantCalls: [][]string{info}, wantDiagnostic: "info failed"},
		{name: "incomplete inventory", inventory: strings.TrimSuffix(matched, "</plist>"), wantCalls: [][]string{info}, wantDiagnostic: "read the attached disk inventory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls [][]string
			inventory := tc.inventory
			run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name != hdiutilPath {
					t.Fatalf("unexpected command %q %v", name, args)
				}
				if args[0] == "attach" {
					cancel()
					return []byte("malformed attach output"), nil
				}
				calls = append(calls, args)
				timeout := detachTimeout
				if args[0] == "info" {
					timeout = attachmentInfoTimeout
				}
				if dl, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(dl) > timeout {
					t.Fatalf("%v used an invalid cleanup context (deadline %v, error %v)", args, dl, ctx.Err())
				}
				switch args[0] {
				case "info":
					return []byte(inventory), tc.infoErr
				case "detach":
					if len(args) == 2 {
						inventory = tc.retry
						return nil, tc.detachErr
					}
					return nil, nil
				default:
					t.Fatalf("unexpected hdiutil arguments %v", args)
					return nil, nil
				}
			}
			logger := discardLogger()
			err := withAttachedDisk(ctx, run, openFakeDiskAttachment, disk, logger, func(string) error {
				t.Fatal("use called without a device in the attach output")
				return nil
			})
			if err == nil || !strings.HasPrefix(err.Error(), outputErr) {
				t.Fatalf("error = %v, want %q first", err, outputErr)
			}
			if !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Fatalf("cleanup calls = %v, want %v", calls, tc.wantCalls)
			}
			if tc.wantDiagnostic == "" {
				// Successful cleanup adds nothing to the attach output error.
				if err.Error() != outputErr {
					t.Fatalf("error = %q, want only %q", err, outputErr)
				}
				return
			}
			if !errors.Is(err, errDiskDetachUnconfirmed) || !strings.Contains(err.Error(), tc.wantDiagnostic) {
				t.Fatalf("error = %v, want unconfirmed detach with %q", err, tc.wantDiagnostic)
			}
			err = cleanupFailedMacOSBuild(run, func() ([]string, error) {
				t.Fatal("staging cleanup should preserve the build without checking mounts")
				return nil, nil
			}, build, logger, err)
			// The cleanup error quotes the retained path, which escapes Windows separators.
			if !strings.Contains(err.Error(), strconv.Quote(build)) || !errors.Is(err, errDiskDetachUnconfirmed) {
				t.Fatalf("cleanup error = %v, want retained staging path and unconfirmed detach", err)
			}
			if _, err := os.Stat(disk); err != nil {
				t.Fatalf("staged disk was not retained: %v", err)
			}
		})
	}
}

func TestWithAttachedDiskPreservesInterruptedHostError(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires a Unix shell")
	}

	disk := stagedDisk(t)
	ready := filepath.Join(t.TempDir(), "ready")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(ready); err == nil {
					cancel()
					return
				}
			}
		}
	}()

	const device = "/dev/disk4"
	detachErr := errors.New("disk busy")
	forceDetachErr := errors.New("forced disk busy")
	var calls [][]string
	run := func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch args[0] {
		case "attach":
			return runHostTool(ctx, "/bin/sh", "-c", `printf '%s' "$1"; printf '%s' 'attach diagnostic' >&2; : > "$2"; exec sleep 60`, "attach-fixture", attachPlist[:disk4EntryEnd], ready)
		case "info":
			return []byte(diskInfoPlist(disk, device)), nil
		case "detach":
			if len(args) > 1 && args[1] == "-force" {
				return nil, forceDetachErr
			}
			return nil, detachErr
		default:
			t.Fatalf("unexpected host arguments %v", args)
			return nil, nil
		}
	}
	err := withAttachedDisk(ctx, run, openFakeDiskAttachment, disk, discardLogger(), func(string) error {
		t.Fatal("use called after a failed attach")
		return nil
	})

	var exitErr *exec.ExitError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
		t.Fatalf("error = %v, want cancellation and a killed subprocess", err)
	}
	if !errors.Is(err, detachErr) || !errors.Is(err, forceDetachErr) || !errors.Is(err, errDiskDetachUnconfirmed) || !strings.Contains(err.Error(), "attach diagnostic") {
		t.Fatalf("error = %v, want the attach diagnostic and detach failure", err)
	}
	wantCalls := [][]string{
		{"attach", "-imagekey", "diskimage-class=CRawDiskImage", "-nomount", "-plist", disk},
		{"info", "-plist"},
		{"detach", device},
		{"info", "-plist"},
		{"detach", "-force", device},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("cleanup calls = %v, want %v", calls, wantCalls)
	}
}

func TestRunHostToolPreservesOrdinaryFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires a Unix shell")
	}

	out, err := runHostTool(t.Context(), "/bin/sh", "-c", "printf stdout; printf stderr >&2; exit 7")
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 || !strings.Contains(err.Error(), "stderr") {
		t.Fatalf("error = %v, want exit status 7 and stderr", err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ordinary failure has a context error: %v", err)
	}
	if string(out) != "stdout" {
		t.Fatalf("stdout = %q, want stdout", out)
	}
}

func TestWithAttachedDiskRecoversInterruptedAttach(t *testing.T) {
	t.Parallel()
	disk := stagedDisk(t)
	const device = "/dev/disk4"
	matched := diskInfoPlist(disk, device)
	// The staged image is also reachable through a symlinked directory and a
	// hard link, so only file identity can tell that these entries are the
	// same file. The other file stands for an unrelated image that reuses the
	// device name.
	dir := filepath.Dir(disk)
	aliasDir := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, aliasDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	hardLink := filepath.Join(dir, "hard-link.img")
	if err := os.Link(disk, hardLink); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	otherFile := filepath.Join(dir, "other.img")
	if err := os.WriteFile(otherFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkedDirectory := diskInfoPlist(filepath.Join(aliasDir, filepath.Base(disk)), device)
	hardLinked := diskInfoPlist(hardLink, device)
	differentFile := diskInfoPlist(otherFile, device)
	relativePath := diskInfoPlist(filepath.Base(disk), device)
	reused := diskInfoPlist(disk+".old", device)
	absent := diskInfoPlist(disk, "/dev/disk5")
	ambiguous := strings.Replace(attachPlist, "</array>", `<dict><key>dev-entry</key><string>/dev/disk9</string></dict></array>`, 1)
	doubleAssociation := strings.Replace(matched, "</dict></array></dict></plist>", `</dict><dict>
		<key>image-path</key><string>/other/disk.img</string>
		<key>system-entities</key><array><dict><key>dev-entry</key><string>/dev/disk4</string></dict></array>
		</dict></array></dict></plist>`, 1)
	info := []string{"info", "-plist"}
	detach := []string{"detach", device}
	force := []string{"detach", "-force", device}
	for _, tc := range []struct {
		name, output    string
		inventories     []string
		infoErr         error
		detachErr       error
		wantCalls       [][]string
		wantUnconfirmed bool
	}{
		{name: "complete output", output: attachPlist, inventories: []string{matched}, wantCalls: [][]string{info, detach}},
		{name: "image path through a symlinked directory", output: attachPlist, inventories: []string{symlinkedDirectory}, wantCalls: [][]string{info, detach}},
		{name: "image path through a hard link", output: attachPlist, inventories: []string{hardLinked}, wantCalls: [][]string{info, detach}},
		{name: "image path names a different existing file", output: attachPlist, inventories: []string{differentFile}, wantCalls: [][]string{info}},
		{name: "image path is relative", output: attachPlist, inventories: []string{relativePath}, wantCalls: [][]string{info}},
		{name: "image path is empty", output: attachPlist, inventories: []string{diskInfoPlist("", device)}, wantCalls: [][]string{info}},
		{name: "tail truncated after complete entry", output: attachPlist[:disk4EntryEnd], inventories: []string{matched}, wantCalls: [][]string{info, detach}},
		{name: "force retry with fresh verification", output: attachPlist, inventories: []string{matched, matched}, detachErr: errors.New("busy"), wantCalls: [][]string{info, detach, info, force}},
		{name: "reuse after normal detach error", output: attachPlist, inventories: []string{matched, reused}, detachErr: errors.New("busy"), wantCalls: [][]string{info, detach, info}, wantUnconfirmed: true},
		{name: "already gone after normal detach error", output: attachPlist, inventories: []string{matched, absent}, detachErr: errors.New("not found"), wantCalls: [][]string{info, detach, info}, wantUnconfirmed: true},
		{name: "device already gone", output: attachPlist, inventories: []string{absent}, wantCalls: [][]string{info}},
		{name: "device now belongs to an unrelated image", output: attachPlist, inventories: []string{reused}, wantCalls: [][]string{info}},
		{name: "same device reported by two images", output: attachPlist, inventories: []string{doubleAssociation}, wantCalls: [][]string{info}},
		{name: "partition attributed to another image", output: attachPlist, inventories: []string{diskInfoPlistEntries(diskInfoPlistEntry(disk, device), diskInfoPlistEntry(otherFile, device+"s1"))}, wantCalls: [][]string{info}},
		{name: "whole-disk device missing from inventory", output: attachPlist, inventories: []string{diskInfoPlist(disk, device+"s1")}, wantCalls: [][]string{info}},
		{name: "inventory lookup fails with output", output: attachPlist, inventories: []string{matched}, infoErr: errors.New("info failed"), wantCalls: [][]string{info}},
		{name: "inventory is incomplete", output: attachPlist, inventories: []string{strings.TrimSuffix(matched, "</plist>")}, wantCalls: [][]string{info}},
		{name: "ambiguous attach output", output: ambiguous},
		{name: "ambiguous attach output with a truncated tail", output: strings.Split(ambiguous, "</array>")[0]},
		{name: "device string is incomplete", output: strings.TrimSuffix(attachPlist[:disk4EntryEnd], "</string>")},
		{name: "partition paths only", output: strings.Replace(attachPlist, "/dev/disk4<", "/dev/disk4s9<", 1)},
		{name: "unrelated plist array", output: strings.Replace(attachPlist, "system-entities", "other", 1)},
		{name: "unstructured device text", output: "attached /dev/disk4"},
		{name: "empty attach output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls [][]string
			run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name != hdiutilPath {
					t.Fatalf("unexpected command %q %v", name, args)
				}
				if args[0] == "attach" {
					cancel()
					return []byte(tc.output), ctx.Err()
				}
				calls = append(calls, args)
				timeout := detachTimeout
				if args[0] == "info" {
					timeout = attachmentInfoTimeout
				}
				if left, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(left) > timeout {
					t.Fatalf("%v used an invalid cleanup context (deadline %v, error %v)", args, left, ctx.Err())
				}
				switch args[0] {
				case "info":
					if len(tc.inventories) == 0 {
						t.Fatal("unexpected info lookup")
					}
					out := tc.inventories[0]
					tc.inventories = tc.inventories[1:]
					return []byte(out), tc.infoErr
				case "detach":
					if len(args) == 2 {
						return nil, tc.detachErr
					}
					return nil, nil
				default:
					t.Fatalf("unexpected hdiutil arguments %v", args)
					return nil, nil
				}
			}
			err := withAttachedDisk(ctx, run, openFakeDiskAttachment, disk, discardLogger(), func(string) error {
				t.Fatal("use called after a failed attach")
				return nil
			})
			if want := "imagebuild: attach the guest disk: context canceled"; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
			if errors.Is(err, errDiskDetachUnconfirmed) != tc.wantUnconfirmed {
				t.Fatalf("error = %v, want unconfirmed detach = %v", err, tc.wantUnconfirmed)
			}
			if !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Fatalf("cleanup calls = %v, want %v", calls, tc.wantCalls)
			}
		})
	}
}

// A canceled build context must not cancel the cleanup, and the cleanup is
// bounded.
func TestWithAttachedDiskDetachesAfterCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	disk := stagedDisk(t)
	f := &fakeHdiutil{attachOut: attachPlist, disk: disk}
	err := withAttachedDisk(ctx, f.run, openFakeDiskAttachment, disk, discardLogger(), func(string) error {
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the cancellation", err)
	}
	if got := f.detaches(); len(got) != 1 {
		t.Fatalf("detach calls = %v", got)
	}
	// The ownership lookup and the detach each run on their own live bounded context.
	for _, call := range []int{len(f.calls) - 2, len(f.calls) - 1} {
		if f.ctxErrs[call] != nil {
			t.Fatalf("%v ran on a canceled context: %v", f.calls[call], f.ctxErrs[call])
		}
	}
	last := len(f.calls) - 1
	if f.ctxErrs[last] != nil {
		t.Fatalf("detach ran on a canceled context: %v", f.ctxErrs[last])
	}
	if d := f.deadlines[last]; d.IsZero() || time.Until(d) > detachTimeout {
		t.Fatalf("detach context deadline = %v, want one within %v", d, detachTimeout)
	}
}

func TestDataVolumeUnmountBeforeDetach(t *testing.T) {
	t.Parallel()
	const data = "disk5s1"
	for _, tc := range []struct {
		name        string
		cancelBuild bool
		stall       bool
		failDetach  bool
	}{
		{name: "provisioning canceled and unmount times out", cancelBuild: true, stall: true},
		{name: "unmount times out and normal detach fails", stall: true, failDetach: true},
		{name: "successful provisioning and cleanup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mnt := filepath.Join(t.TempDir(), "mnt")
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				disk := stagedDisk(t)
				f := &fakeHdiutil{attachOut: attachPlist, disk: disk}
				if tc.failDetach {
					f.detachErrs = []error{errors.New("resource busy")}
				}
				run := func(toolCtx context.Context, name string, args ...string) ([]byte, error) {
					if name == hdiutilPath {
						if args[0] == "detach" && toolCtx.Err() != nil {
							t.Fatalf("detach started with a canceled context: %v", toolCtx.Err())
						}
						return f.run(toolCtx, name, args...)
					}
					f.calls = append(f.calls, append([]string{name}, args...))
					if args[0] != "unmount" {
						return nil, nil
					}
					if err := toolCtx.Err(); err != nil {
						t.Fatalf("unmount started with a canceled context: %v", err)
					}
					if deadline, ok := toolCtx.Deadline(); !ok || time.Until(deadline) != unmountTimeout {
						t.Fatalf("unmount deadline = %v, want a fresh %v deadline", deadline, unmountTimeout)
					}
					if tc.stall {
						<-toolCtx.Done()
						return nil, errors.New("signal: killed")
					}
					return nil, nil
				}
				provisionErr := errors.New("enable ownership: context canceled")
				err := withAttachedDisk(ctx, run, openFakeDiskAttachment, disk, discardLogger(), func(string) error {
					return withMountedDataVolume(ctx, run, data, mnt, func() error {
						if tc.cancelBuild {
							cancel()
							return provisionErr
						}
						return nil
					})
				})
				if tc.cancelBuild && !errors.Is(err, provisionErr) {
					t.Fatalf("error = %v, want the original error %v", err, provisionErr)
				}
				if tc.stall && (!errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "unmount the guest Data volume")) {
					t.Fatalf("error = %v, want a Data volume unmount timeout", err)
				}
				if !tc.stall && err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				want := [][]string{
					{diskutilPath, "mount", "-mountPoint", mnt, data},
					{diskutilPath, "unmount", mnt},
					{hdiutilPath, "info", "-plist"},
					{hdiutilPath, "detach", "/dev/disk4"},
				}
				if tc.failDetach {
					want = append(want, []string{hdiutilPath, "info", "-plist"}, []string{hdiutilPath, "detach", "-force", "/dev/disk4"})
				}
				if got := f.calls[1:]; !reflect.DeepEqual(got, want) {
					t.Fatalf("calls after attach = %v, want %v", got, want)
				}
			})
		})
	}
}

// The inventory can be accurate when it returns even if the device name
// identifies a different attachment when cleanup acts.
func TestWithAttachedDiskPreservesReassignedDeviceAtDispatch(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"normal", "forced"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			disk := stagedDisk(t)
			unrelated := stagedDisk(t)
			const dev = "/dev/disk4"
			owner := disk
			unrelatedAttached := true
			var attempts, handles int
			gone := errors.New("the opened attachment was removed")
			run := func(_ context.Context, tool string, args ...string) ([]byte, error) {
				if tool != hdiutilPath {
					t.Fatalf("unexpected tool %s %v", tool, args)
				}
				switch args[0] {
				case "attach":
					return []byte(attachPlist), nil
				case "info":
					if handles != 1 {
						t.Fatalf("inventory has %d open handles, want exactly one", handles)
					}
					return []byte(diskInfoPlist(owner, dev)), nil
				default:
					t.Fatalf("unexpected command %v", args)
					return nil, nil
				}
			}
			open := func(_ hostRunner, whole string) (openDiskAttachment, error) {
				if whole != "disk4" || handles != 0 {
					t.Fatalf("open %s with %d existing handles", whole, handles)
				}
				openedOwner := owner
				handles++
				return fakeDiskAttachment{
					closeFunc: func() { handles-- },
					detachFunc: func(_ context.Context, force bool) error {
						attempts++
						if name == "forced" && !force {
							return errors.New("staged disk is busy")
						}
						// Change the name's owner after verification. The
						// opened handle still identifies the old attachment.
						owner = unrelated
						if openedOwner == unrelated {
							unrelatedAttached = false
						}
						return gone
					},
				}, nil
			}
			err := withAttachedDisk(t.Context(), run, open, disk, discardLogger(), func(string) error { return nil })
			t.Logf("dispatch=%s attempts=%d unrelated_attached=%t open_handles=%d error=%v", name, attempts, unrelatedAttached, handles, err)
			if !unrelatedAttached || handles != 0 {
				t.Fatalf("cleanup left unrelated_attached=%t and open_handles=%d", unrelatedAttached, handles)
			}
			if name == "normal" && (attempts != 1 || err != nil) {
				t.Fatalf("normal cleanup made %d attempts and returned %v, want one attempt and confirmed absence", attempts, err)
			}
			if name == "forced" && (attempts != 2 || !errors.Is(err, gone) || !errors.Is(err, errDiskDetachUnconfirmed)) {
				t.Fatalf("forced cleanup made %d attempts and returned %v, want two attempts and unconfirmed detach", attempts, err)
			}
		})
	}
}

func TestWithAttachedDiskBoundsDeviceOpenAndClose(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		stallAttempt   int
		stallOpen      bool
		wantDispatches []int
	}{
		{name: "normal open", stallAttempt: 1, stallOpen: true},
		{name: "normal close", stallAttempt: 1, wantDispatches: []int{1}},
		{name: "forced open", stallAttempt: 2, stallOpen: true, wantDispatches: []int{1}},
		{name: "forced close", stallAttempt: 2, wantDispatches: []int{1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				disk := stagedDisk(t)
				build := filepath.Dir(disk)
				const stall = detachTimeout + time.Second
				var opens int
				var dispatches, closes []int
				run := func(_ context.Context, tool string, args ...string) ([]byte, error) {
					switch {
					case tool == hdiutilPath && args[0] == "attach":
						return []byte(attachPlist), nil
					case tool == hdiutilPath && args[0] == "info":
						return []byte(diskInfoPlist(disk, "/dev/disk4")), nil
					default:
						t.Errorf("unexpected host command %s %v", tool, args)
						return nil, errors.New("unexpected host command")
					}
				}
				open := func(_ hostRunner, whole string) (openDiskAttachment, error) {
					if whole != "disk4" {
						t.Errorf("opened %s, want disk4", whole)
					}
					opens++
					id := opens
					if id == tc.stallAttempt && tc.stallOpen {
						time.Sleep(stall)
					}
					return fakeDiskAttachment{
						detachFunc: func(ctx context.Context, force bool) error {
							dispatches = append(dispatches, id)
							if err := ctx.Err(); err != nil || force != (id == 2) {
								t.Errorf("detach on handle %d used force=%t with context error %v", id, force, err)
							}
							if id == 1 {
								return errors.New("disk busy")
							}
							return nil
						},
						closeFunc: func() {
							if id == tc.stallAttempt && !tc.stallOpen {
								time.Sleep(stall)
							}
							closes = append(closes, id)
						},
					}, nil
				}

				started := time.Now()
				logger := discardLogger()
				err := withAttachedDisk(t.Context(), run, open, disk, logger, func(string) error { return nil })
				if elapsed := time.Since(started); elapsed != detachTimeout {
					t.Errorf("cleanup returned after %v, want %v", elapsed, detachTimeout)
				}
				if !errors.Is(err, errDiskDetachUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("cleanup error = %v, want unconfirmed detach and deadline exceeded", err)
				}
				err = cleanupFailedMacOSBuild(run, func() ([]string, error) {
					t.Error("staging cleanup checked mounts despite unconfirmed detach")
					return nil, nil
				}, build, logger, err)
				if !errors.Is(err, errDiskDetachUnconfirmed) {
					t.Errorf("staging cleanup error = %v, want unconfirmed detach", err)
				}
				if _, err := os.Stat(disk); err != nil {
					t.Errorf("staging did not retain the disk: %v", err)
				}

				// The stuck operation can finish later. Its worker must close
				// only its own handle and avoid any further detach calls.
				time.Sleep(stall)
				synctest.Wait()
				if opens != tc.stallAttempt || !reflect.DeepEqual(dispatches, tc.wantDispatches) {
					t.Errorf("opens = %d, dispatches = %v, want %d and %v", opens, dispatches, tc.stallAttempt, tc.wantDispatches)
				}
				wantCloses := []int{1, 2}[:tc.stallAttempt]
				if !reflect.DeepEqual(closes, wantCloses) {
					t.Errorf("closed handles = %v, want %v", closes, wantCloses)
				}
				t.Logf("dispatches=%v closed_handles=%v staging_error=%v", dispatches, closes, err)
			})
		})
	}
}

// A unique inventory match with the original whole disk permits each detach.
func TestWithAttachedDiskChecksOwnershipBeforeEachDetach(t *testing.T) {
	t.Parallel()
	disk := stagedDisk(t)
	otherDisk := stagedDisk(t)
	match := diskInfoPlist(disk, "/dev/disk4")
	absent := diskInfoPlist(otherDisk, "/dev/disk9")
	otherDevice := diskInfoPlist(disk, "/dev/disk5")
	sharedDevice := diskInfoPlistEntries(diskInfoPlistEntry(disk, "/dev/disk4"), diskInfoPlistEntry(otherDisk, "/dev/disk4s1"))
	lookupFailure := errors.New("info failed")
	busy := errors.New("resource busy")
	useErr := errors.New("provisioning failed")
	info := []string{"info", "-plist"}
	detach := []string{"detach", "/dev/disk4"}
	force := []string{"detach", "-force", "/dev/disk4"}
	// normalDetachDelay is the budget that the failing normal detach consumes.
	const normalDetachDelay = 30 * time.Millisecond

	for _, tc := range []struct {
		name       string
		infos      []fakeInfo
		detachErrs []error
		openErr    error
		wantCalls  [][]string
		wantUnconf string // empty means cleanup must finish without error
	}{
		{name: "normal check matches", infos: []fakeInfo{{out: match}}, wantCalls: [][]string{info, detach}},
		{name: "normal check finds the image absent", infos: []fakeInfo{{out: absent}}, wantCalls: [][]string{info}},
		{name: "absent image with no device to open", infos: []fakeInfo{{out: absent}}, openErr: os.ErrNotExist, wantCalls: [][]string{info}},
		{name: "matching image with no device to open", infos: []fakeInfo{{out: match}}, openErr: os.ErrNotExist, wantCalls: [][]string{info}, wantUnconf: "open the guest disk"},
		{name: "normal check finds an empty inventory", infos: []fakeInfo{{out: "<plist><dict><key>images</key><array/></dict></plist>"}}, wantCalls: [][]string{info}},
		{name: "normal check finds another device", infos: []fakeInfo{{out: otherDevice}}, wantCalls: [][]string{info}, wantUnconf: "associates the staged image with disk5"},
		{name: "normal check finds the device shared with another image", infos: []fakeInfo{{out: sharedDevice}}, wantCalls: [][]string{info}, wantUnconf: "another image"},
		{name: "normal check lookup fails", infos: []fakeInfo{{err: lookupFailure}}, wantCalls: [][]string{info}, wantUnconf: "info failed"},
		{name: "normal check reads an incomplete inventory", infos: []fakeInfo{{out: strings.TrimSuffix(match, "</plist>")}}, wantCalls: [][]string{info}, wantUnconf: "read the attached disk inventory"},
		{
			name: "forced check matches", infos: []fakeInfo{{out: match}, {out: match}}, detachErrs: []error{busy},
			wantCalls: [][]string{info, detach, info, force},
		},
		{
			name: "forced check finds the image absent", infos: []fakeInfo{{out: match}, {out: absent}}, detachErrs: []error{busy},
			wantCalls: [][]string{info, detach, info},
		},
		{
			name: "forced check finds another device", infos: []fakeInfo{{out: match}, {out: otherDevice}}, detachErrs: []error{busy},
			wantCalls: [][]string{info, detach, info}, wantUnconf: "resource busy",
		},
		{
			name: "forced check lookup fails", infos: []fakeInfo{{out: match}, {err: lookupFailure}}, detachErrs: []error{busy},
			wantCalls: [][]string{info, detach, info}, wantUnconf: "info failed",
		},
	} {
		for _, provisioningFails := range []bool{false, true} {
			name := tc.name
			if provisioningFails {
				name += " after a provisioning error"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f := &fakeHdiutil{attachOut: attachPlist, disk: disk, infos: tc.infos, detachErrs: tc.detachErrs, detachDelay: normalDetachDelay}
				open := func(run hostRunner, whole string) (openDiskAttachment, error) {
					if tc.openErr != nil {
						return nil, tc.openErr
					}
					return openFakeDiskAttachment(run, whole)
				}
				err := withAttachedDisk(context.Background(), f.run, open, disk, discardLogger(), func(string) error {
					if provisioningFails {
						return useErr
					}
					return nil
				})
				if got := f.commands(); !reflect.DeepEqual(got, tc.wantCalls) {
					t.Fatalf("commands after the attach = %v, want %v", got, tc.wantCalls)
				}
				for i, call := range f.calls[1:] {
					deadline := f.deadlines[i+1]
					timeout := detachTimeout
					if call[1] == "info" {
						timeout = attachmentInfoTimeout
					}
					if f.ctxErrs[i+1] != nil || deadline.IsZero() || time.Until(deadline) > timeout {
						t.Fatalf("%v used an unbounded or canceled context (deadline %v, error %v)", call, deadline, f.ctxErrs[i+1])
					}
				}
				// The forced attempt starts after the normal attempt consumed
				// normalDetachDelay, so its own timeout ends at least that much
				// later. A forced attempt that reuses the first deadline fails.
				var normalDeadline, forceDeadline time.Time
				for i, call := range f.calls {
					switch {
					case reflect.DeepEqual(call[1:], detach):
						normalDeadline = f.deadlines[i]
					case reflect.DeepEqual(call[1:], force):
						forceDeadline = f.deadlines[i]
					}
				}
				if !forceDeadline.IsZero() {
					if got := forceDeadline.Sub(normalDeadline); got < normalDetachDelay {
						t.Fatalf("forced detach deadline is %v after the normal one, want at least %v (an independent budget)", got, normalDetachDelay)
					}
				}
				if errors.Is(err, useErr) != provisioningFails {
					t.Fatalf("error = %v, want the provisioning error = %v", err, provisioningFails)
				}
				if tc.wantUnconf == "" {
					var want error
					if provisioningFails {
						want = useErr
					}
					// Compare identity: errors.Is would accept a joined cleanup error.
					if err != want {
						t.Fatalf("error = %v, want exactly %v", err, want)
					}
					return
				}
				if !errors.Is(err, errDiskDetachUnconfirmed) || !strings.Contains(err.Error(), tc.wantUnconf) {
					t.Fatalf("error = %v, want unconfirmed detach containing %q", err, tc.wantUnconf)
				}
			})
		}
	}
}
