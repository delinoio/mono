// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
)

const emptyDiskInventory = "<plist><dict><key>images</key><array/></dict></plist>"

func TestMacOSStaleBuildRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		aliasRoot bool
		mountPath string
		mountList func(t *testing.T, build string) []string
		wantSkip  bool
		mountErr  error
		inventory func(t *testing.T, build string) string
		infoErr   error
		wantErr   string
		// namesMount requires the error to quote the first reported mount path.
		namesMount bool
	}{
		{name: "active Data mount", mountPath: "mnt", wantErr: "is still active"},
		{name: "mount at staging root", mountPath: ".", wantErr: "is still active"},
		{name: "unavailable mount table", mountErr: errors.New("mount table unavailable"), wantErr: "mount table unavailable"},
		{name: "inconclusive mount point", mountPath: "vanished", wantErr: "verify host mount point"},
		{name: "unrelated mount vanished", mountList: func(t *testing.T, _ string) []string {
			return []string{filepath.Join(t.TempDir(), "elsewhere", "vanished")}
		}, wantSkip: true},
		{name: "unrelated mount below an unreadable directory", mountList: func(t *testing.T, _ string) []string {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("requires Unix permissions and a non-root user")
			}
			locked := filepath.Join(t.TempDir(), "locked")
			mount := filepath.Join(locked, "mnt")
			if err := os.MkdirAll(mount, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(locked, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(locked, 0o700); err != nil {
					t.Error(err)
				}
			})
			if _, err := os.Stat(mount); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("mount stat error = %v, want os.ErrPermission", err)
			}
			return []string{mount}
		}, wantSkip: true},
		{name: "vanished mount below a similarly named sibling", mountPath: "../macos.build-other/vanished", wantSkip: true},
		{name: "vanished mount below staging in another letter case", mountList: func(_ *testing.T, build string) []string {
			return []string{filepath.Join(strings.ToUpper(build), "vanished")}
		}, wantErr: "verify host mount point"},
		{name: "vanished mount below the resolved staging path", aliasRoot: true, mountList: func(t *testing.T, build string) []string {
			resolvedBuild, err := filepath.EvalSymlinks(build)
			if err != nil {
				t.Fatal(err)
			}
			return []string{filepath.Join(resolvedBuild, "vanished")}
		}, wantErr: "verify host mount point"},
		{name: "vanished mount below a Data-volume alias", mountList: func(t *testing.T, build string) []string {
			if runtime.GOOS == "windows" {
				t.Skip("requires Unix absolute paths")
			}
			resolvedBuild, err := filepath.EvalSymlinks(build)
			if err != nil {
				t.Fatal(err)
			}
			if withoutDataPrefix, ok := strings.CutPrefix(resolvedBuild, macOSDataVolume+"/"); ok {
				return []string{"/" + withoutDataPrefix + "/vanished"}
			}
			return []string{macOSDataVolume + resolvedBuild + "/vanished"}
		}, wantErr: "verify host mount point"},
		{name: "vanished mount below a symlink to staging", mountList: func(t *testing.T, build string) []string {
			return []string{filepath.Join(macOSTestSymlink(t, build), "vanished")}
		}, wantErr: "verify host mount point"},
		{name: "vanished mount below a symlink into staging", mountList: func(t *testing.T, build string) []string {
			return []string{filepath.Join(macOSTestSymlink(t, filepath.Join(build, "mnt")), "vanished")}
		}, wantErr: "verify host mount point"},
		{name: "readable alias below staging", mountList: func(t *testing.T, build string) []string {
			return []string{macOSTestSymlink(t, filepath.Join(build, "mnt"))}
		}, wantErr: "is still active", namesMount: true},
		{name: "readable alias to the staging root", mountList: func(t *testing.T, build string) []string {
			return []string{macOSTestSymlink(t, build)}
		}, wantErr: "is still active", namesMount: true},
		{name: "readable alias to an unrelated directory", mountList: func(t *testing.T, build string) []string {
			return []string{macOSTestSymlink(t, build+"-other")}
		}},
		{name: "active mount after an unrelated mount vanished", mountList: func(_ *testing.T, build string) []string {
			return []string{filepath.Join(build+"-other", "vanished"), filepath.Join(build, "mnt")}
		}, wantSkip: true, wantErr: "is still active"},
		{name: "relative mount point", mountList: func(*testing.T, string) []string {
			return []string{"relative"}
		}, wantErr: "invalid host mount point"},
		{name: "attached disk after an unrelated mount vanished", mountPath: "../macos.build-other/vanished", wantSkip: true, inventory: func(_ *testing.T, build string) string {
			return diskInfoPlist(filepath.Join(build, images.MacOSDisk), "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "attached without a mount", inventory: func(_ *testing.T, build string) string {
			return diskInfoPlist(filepath.Join(build, images.MacOSDisk), "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "distinct case-equivalent disk", inventory: func(t *testing.T, build string) string {
			sibling := filepath.Join(filepath.Dir(build), "MACOS.BUILD")
			if err := os.Mkdir(sibling, 0o700); errors.Is(err, os.ErrExist) {
				t.Skip("requires a case-sensitive filesystem")
			} else if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(sibling, images.MacOSDisk)
			if err := os.WriteFile(path, []byte("sibling"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if got, err := os.ReadFile(path); err != nil || string(got) != "sibling" {
					t.Errorf("sibling disk = %q, %v", got, err)
				}
			})
			return diskInfoPlist(path, "/dev/disk4")
		}},
		{name: "attached disk alias", inventory: func(t *testing.T, build string) string {
			alias := filepath.Join(build+"-other", "linked.img")
			if err := os.Link(filepath.Join(build, images.MacOSDisk), alias); err != nil {
				t.Fatal(err)
			}
			return diskInfoPlist(alias, "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "missing case-equivalent path", inventory: func(t *testing.T, build string) string {
			sibling := filepath.Join(filepath.Dir(build), "MACOS.BUILD")
			if _, err := os.Stat(sibling); err == nil {
				t.Skip("requires a case-sensitive filesystem")
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return diskInfoPlist(filepath.Join(sibling, images.MacOSDisk), "/dev/disk4")
		}, wantErr: "is still attached"},
		{name: "unavailable attachments", infoErr: errors.New("hdiutil unavailable"), wantErr: "hdiutil unavailable"},
		{name: "truncated inventory", inventory: func(*testing.T, string) string {
			return strings.TrimSuffix(emptyDiskInventory, "</plist>")
		}, wantErr: "attached disk inventory"},
		{name: "inventory without images array", inventory: func(*testing.T, string) string {
			return "<plist><dict><key>images</key><dict/></dict></plist>"
		}, wantErr: "no images array"},
		{name: "inventory without image path", inventory: func(*testing.T, string) string {
			return diskInfoPlist("", "/dev/disk4")
		}, wantErr: "invalid image path"},
		{name: "detached with an unrelated mounted image", mountPath: "../macos.build-other/mnt", inventory: func(_ *testing.T, build string) string {
			return diskInfoPlist(filepath.Join(build+"-other", images.MacOSDisk), "/dev/disk4")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.aliasRoot {
				root = macOSTestSymlink(t, root)
			}
			build := filepath.Join(root, "macos.build")
			sentinel := filepath.Join(build, "mnt", "sentinel")
			if err := os.MkdirAll(filepath.Dir(sentinel), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(build+"-other", "mnt"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{sentinel, filepath.Join(build, images.MacOSDisk), filepath.Join(build+"-other", images.MacOSDisk)} {
				if err := os.WriteFile(path, []byte("preserve"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var mountPaths []string
			switch {
			case tc.mountList != nil:
				mountPaths = tc.mountList(t, build)
			case tc.mountPath != "":
				mountPaths = []string{filepath.Join(build, tc.mountPath)}
			}
			mounts := func() ([]string, error) { return mountPaths, tc.mountErr }
			run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name != hdiutilPath || strings.Join(args, " ") != "info -plist" {
					t.Fatalf("unexpected host tool: %s %v", name, args)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("attachment check has no deadline")
				}
				if tc.inventory != nil {
					return []byte(tc.inventory(t, build)), tc.infoErr
				}
				return []byte(emptyDiskInventory), tc.infoErr
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			err := removeMacOSBuild(t.Context(), run, mounts, build, logger)
			if tc.wantSkip {
				var record struct {
					Level      string `json:"level"`
					Message    string `json:"msg"`
					MountPoint string `json:"mount_point"`
					Error      string `json:"error"`
				}
				if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
					t.Fatalf("decode skipped mount log: %v (log %q)", err, logs.String())
				}
				if record.Level != "DEBUG" || record.Message != "skipped unverifiable host mount point" ||
					record.MountPoint != mountPaths[0] || record.Error == "" {
					t.Fatalf("unexpected skipped mount log: %+v", record)
				}
			} else if logs.Len() != 0 {
				t.Fatalf("unexpected log: %s", logs.String())
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), strconv.Quote(build)) {
					t.Fatalf("cleanup error = %v, want quoted staging path %q and %q", err, build, tc.wantErr)
				}
				if got, err := os.ReadFile(sentinel); err != nil || string(got) != "preserve" {
					t.Fatalf("staged sentinel = %q, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(build); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staging stat error = %v, want os.ErrNotExist", err)
			}
			// Cleanup is limited to staging: the sibling image stays unchanged.
			sibling := filepath.Join(build+"-other", images.MacOSDisk)
			if got, err := os.ReadFile(sibling); err != nil || string(got) != "preserve" {
				t.Fatalf("sibling disk = %q, %v", got, err)
			}
		})
	}
}

func macOSTestSymlink(t *testing.T, target string) string {
	t.Helper()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(target, alias); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create a symlink: %v", err)
		}
		t.Fatal(err)
	}
	return alias
}

// TestMacOSFailedBuildKeepsStagingWhenTheFirstBootVMMayRun covers the error
// that a failed first boot returns when its bounded stop is unconfirmed: the
// error joins the original start failure with vzrt.ErrVMMayRun, and staging,
// which the VM may still use, stays.
func TestMacOSFailedBuildKeepsStagingWhenTheFirstBootVMMayRun(t *testing.T) {
	t.Parallel()
	build := t.TempDir()
	startErr := errors.New("imagebuild: start the first boot: framework failure")
	buildErr := errors.Join(startErr, fmt.Errorf("%w: stop timeout", vzrt.ErrVMMayRun))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := cleanupFailedMacOSBuild(nil, func() ([]string, error) {
		t.Fatal("cleanup inspected host state although the VM may still run")
		return nil, nil
	}, build, logger, buildErr)
	if !errors.Is(err, startErr) || !errors.Is(err, vzrt.ErrVMMayRun) {
		t.Fatalf("error = %v, want the start failure and ErrVMMayRun", err)
	}
	if _, err := os.Stat(build); err != nil {
		t.Fatalf("staging stat error = %v, want the directory retained", err)
	}
}

// TestMacOSCanceledFirstBootStaging covers a build that ended because the
// parent context ended during first boot. When the VM stop is unconfirmed, the
// error matches the context error, the stop failure and vzrt.ErrVMMayRun, and
// staging stays. When the stop is confirmed, the error is the context error
// alone and staging is removed. The operation context is ended when cleanup
// runs, and the fake host runner fails when cleanup passes it a host command.
func TestMacOSCanceledFirstBootStaging(t *testing.T) {
	t.Parallel()
	stopErr := errors.New("framework rejected the stop")
	for _, tt := range []struct {
		name         string
		ctxErr       error
		stopFailed   bool
		wantStaging  bool
		wantSentinel []error
	}{
		{name: "canceled with an unconfirmed stop", ctxErr: context.Canceled, stopFailed: true, wantStaging: true, wantSentinel: []error{context.Canceled, stopErr, vzrt.ErrVMMayRun}},
		{name: "deadline with an unconfirmed stop", ctxErr: context.DeadlineExceeded, stopFailed: true, wantStaging: true, wantSentinel: []error{context.DeadlineExceeded, stopErr, vzrt.ErrVMMayRun}},
		{name: "canceled with a confirmed stop", ctxErr: context.Canceled, wantSentinel: []error{context.Canceled}},
		{name: "deadline with a confirmed stop", ctxErr: context.DeadlineExceeded, wantSentinel: []error{context.DeadlineExceeded}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			build := images.BuildDir(dir)
			// The operation context ends inside the build callback with the
			// error under test, as when the parent context ends during first
			// boot.
			ctx, cancel := context.WithCancel(t.Context())
			if tt.ctxErr == context.DeadlineExceeded {
				ctx, cancel = context.WithTimeout(t.Context(), 10*time.Millisecond)
			}
			defer cancel()
			// Cleanup must not reuse the ended operation context for its
			// host commands: they would fail and keep staging that is unused.
			var runCalls atomic.Int32
			run := func(runCtx context.Context, _ string, _ ...string) ([]byte, error) {
				runCalls.Add(1)
				if err := runCtx.Err(); err != nil {
					t.Errorf("host command received an ended context: %v", err)
					return nil, err
				}
				return []byte(emptyDiskInventory), nil
			}
			mountPoints := func() ([]string, error) { return nil, nil }
			err := withMacOSBuildDir(ctx, dir, Options{}, slog.New(slog.NewTextHandler(io.Discard, nil)), run, mountPoints, func(build string) error {
				writeMacOSFixture(t, build, "staged")
				if tt.ctxErr == context.Canceled {
					cancel()
				}
				<-ctx.Done()
				if !errors.Is(ctx.Err(), tt.ctxErr) {
					t.Fatalf("operation context error = %v, want %v", ctx.Err(), tt.ctxErr)
				}
				err := fmt.Errorf("imagebuild: provisioning command %q interrupted: %w", "/usr/sbin/networksetup", tt.ctxErr)
				if tt.stopFailed {
					return errors.Join(err, fmt.Errorf("%w: %w", vzrt.ErrVMMayRun, stopErr))
				}
				return err
			})
			if !tt.stopFailed && runCalls.Load() == 0 {
				t.Error("cleanup ran no host command, so the ended-context check proved nothing")
			}
			for _, want := range tt.wantSentinel {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want it to match %v", err, want)
				}
			}
			if !tt.stopFailed && (errors.Is(err, vzrt.ErrVMMayRun) || errors.Is(err, stopErr)) {
				t.Fatalf("error = %v, want no stop failure after a confirmed stop", err)
			}
			_, statErr := os.Stat(build)
			if tt.wantStaging && statErr != nil {
				t.Fatalf("staging stat error = %v, want the directory retained", statErr)
			}
			if !tt.wantStaging && !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("staging stat error = %v, want os.ErrNotExist", statErr)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("installed image stat error = %v, want os.ErrNotExist", err)
			}
		})
	}
}
