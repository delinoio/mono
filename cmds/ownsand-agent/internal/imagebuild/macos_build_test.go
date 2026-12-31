// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestMacOSImagePublication(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name            string
		cancelAfterBoot bool
		wantErr         error
	}{
		{name: "canceled after first boot", cancelAfterBoot: true, wantErr: context.Canceled},
		{name: "canceled before exchange", wantErr: context.Canceled},
		{name: "deadline before exchange", wantErr: context.DeadlineExceeded},
		{name: "live context"},
	} {
		t.Run(tt.name+"/replacement", func(t *testing.T) {
			testMacOSImagePublication(t, true, tt.cancelAfterBoot, tt.wantErr)
		})
		t.Run(tt.name+"/first install", func(t *testing.T) {
			testMacOSImagePublication(t, false, tt.cancelAfterBoot, tt.wantErr)
		})
	}
}

func testMacOSImagePublication(t *testing.T, previous, cancelAfterBoot bool, wantErr error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS
		const helper = "staged-helper"
		root := t.TempDir()
		dir := filepath.Join(root, images.MacOSDir)
		var previousMetadata []byte
		if previous {
			writeMacOSFixture(t, dir, "previous")
			if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
				t.Fatal(err)
			}
			var err error
			previousMetadata, err = os.ReadFile(filepath.Join(dir, images.MetadataFile))
			if err != nil {
				t.Fatal(err)
			}
		}
		ipsw := filepath.Join(root, "operator.ipsw")
		if err := os.WriteFile(ipsw, []byte("operator restore image"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Install removes this incomplete backup as its last step before
		// checking the context and exchanging directories.
		old := images.OldDir(dir)
		if err := os.Mkdir(old, 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		gated := publicationGateContext{Context: ctx, beforeErr: func() {
			if cancelAfterBoot || wantErr == nil || ctx.Err() != nil {
				return
			}
			if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
				return
			}
			if wantErr == context.DeadlineExceeded {
				<-ctx.Done() // Let the synctest clock reach the deadline.
			} else {
				cancel()
			}
		}}
		run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return []byte(emptyDiskInventory), nil
		}
		mountPoints := func() ([]string, error) { return nil, nil }
		err := withMacOSBuildDir(gated, dir, Options{IPSW: ipsw}, slog.Default(), run, mountPoints, func(build string) error {
			writeMacOSFixture(t, build, "staged")
			err := finishMacOSImage(gated, dir, images.Metadata{GuestOS: guestOS}, "", os.Remove, func() (string, error) {
				if cancelAfterBoot {
					cancel()
				}
				return helper, nil
			})
			if cancelAfterBoot {
				if _, err := os.Stat(filepath.Join(build, images.MetadataFile)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("metadata after canceled first boot = %v, want os.ErrNotExist", err)
				}
			}
			return err
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("build error = %v, want %v", err, wantErr)
		}
		if _, err := os.Stat(images.BuildDir(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("staging after build = %v, want os.ErrNotExist", err)
		}
		if got, err := os.ReadFile(ipsw); err != nil || string(got) != "operator restore image" {
			t.Errorf("operator IPSW = %q, %v", got, err)
		}
		switch {
		case wantErr == nil:
			assertMacOSFixture(t, dir, helper, "staged")
		case previous:
			assertMacOSFixture(t, dir, "previous", "previous")
			if got, err := os.ReadFile(filepath.Join(dir, images.MetadataFile)); err != nil || !bytes.Equal(got, previousMetadata) {
				t.Errorf("installed metadata changed: got %q, %v", got, err)
			}
		default:
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("first install after cancellation = %v, want os.ErrNotExist", err)
			}
		}
	})
}

type publicationGateContext struct {
	context.Context
	beforeErr func()
}

func (c publicationGateContext) Err() error {
	c.beforeErr()
	return c.Context.Err()
}

func writeMacOSFixture(t *testing.T, dir, contents string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// assertMacOSFixture checks the metadata and the contents of every artifact that
// writeMacOSFixture creates, so a missing or wrong-version file fails.
func assertMacOSFixture(t *testing.T, dir, helperVersion, contents string) {
	t.Helper()
	metadata, err := images.ReadMetadata(dir)
	if err != nil || metadata.GuestVersion != helperVersion {
		t.Fatalf("installed helper version = %q, %v, want %q", metadata.GuestVersion, err, helperVersion)
	}
	for _, file := range []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel} {
		got, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(got) != contents {
			t.Errorf("installed %s = %q, %v, want %q", file, got, err, contents)
		}
	}
}

func TestFinishMacOSImageSkipsFirstBootWhenCanceled(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		make func(t *testing.T) (context.Context, error)
	}{
		{name: "canceled", make: func(t *testing.T) (context.Context, error) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return ctx, context.Canceled
		}},
		{name: "deadline exceeded", make: func(t *testing.T) (context.Context, error) {
			ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
			t.Cleanup(cancel)
			return ctx, context.DeadlineExceeded
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, want := tt.make(t)
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			bootCalls := 0
			err := finishMacOSImage(ctx, dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS}, "", os.Remove, func() (string, error) {
				bootCalls++
				return "helper", nil
			})
			if !errors.Is(err, want) {
				t.Fatalf("finishMacOSImage error = %v, want %v", err, want)
			}
			if bootCalls != 0 {
				t.Errorf("first boot calls = %d, want 0", bootCalls)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("installed image after canceled build = %v, want os.ErrNotExist", err)
			}
		})
	}
}

// TestFinishMacOSImageAfterCancelDuringDiskCleanup covers the handoff from
// disk provisioning to first boot: the Data volume unmount and the detach run
// on independent cleanup contexts and can succeed after the build ended, so
// the first boot must still be skipped.
func TestFinishMacOSImageAfterCancelDuringDiskCleanup(t *testing.T) {
	t.Parallel()
	// The build deadline plus the one-second overshoot used by the fixture must
	// stay inside both cleanup timeouts, or the cleanup contexts would expire
	// together with the build context and the test would stop covering them.
	const buildDeadline = 10 * time.Second
	const _ = uint(unmountTimeout - buildDeadline - time.Second - 1)
	const _ = uint(detachTimeout - buildDeadline - time.Second - 1)
	const data = "disk5s1"
	for _, tc := range []struct {
		name         string
		cancelIn     string // "unmount", "detach" or "provision"
		deadline     bool
		unmountErr   error
		installed    bool
		wantErr      error
		wantUnmount  bool
		wantBootSkip bool
	}{
		{name: "canceled in unmount, no installed image", cancelIn: "unmount", wantErr: context.Canceled},
		{name: "canceled in detach, installed image kept", cancelIn: "detach", installed: true, wantErr: context.Canceled},
		{name: "deadline in unmount", cancelIn: "unmount", deadline: true, wantErr: context.DeadlineExceeded},
		{name: "deadline in detach, installed image kept", cancelIn: "detach", deadline: true, installed: true, wantErr: context.DeadlineExceeded},
		{name: "unmount error wins over cancellation", cancelIn: "unmount", unmountErr: errors.New("unmount failed"), wantErr: errors.New("unmount failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			if tc.installed {
				writeMacOSFixture(t, dir, "previous")
				if err := images.WriteMetadata(dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, GuestVersion: "previous"}); err != nil {
					t.Fatal(err)
				}
			}
			mnt := filepath.Join(t.TempDir(), "mnt")
			synctest.Test(t, func(t *testing.T) {
				var ctx context.Context
				var cancel context.CancelFunc
				if tc.deadline {
					ctx, cancel = context.WithTimeout(context.Background(), buildDeadline)
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()
				end := func(toolCtx context.Context) {
					if tc.deadline {
						// Sleep just past the build deadline; the fake clock makes this
						// instant. The sleep stays below the cleanup timeouts so the
						// cleanup command context is still live afterwards.
						time.Sleep(buildDeadline + time.Second)
					} else {
						cancel()
					}
					if ctx.Err() == nil {
						t.Errorf("build context error = nil, want it to have ended")
					}
					if err := toolCtx.Err(); err != nil {
						t.Errorf("cleanup command context = %v after the build ended, want it live", err)
					}
				}
				disk := stagedDisk(t)
				f := &fakeHdiutil{attachOut: attachPlist, disk: disk}
				var order []string
				run := func(toolCtx context.Context, name string, args ...string) ([]byte, error) {
					if name == hdiutilPath {
						if args[0] == "detach" {
							order = append(order, "detach")
							if _, ok := toolCtx.Deadline(); !ok || toolCtx.Err() != nil {
								t.Errorf("detach context = %v, want a live bounded context", toolCtx.Err())
							}
							if tc.cancelIn == "detach" {
								end(toolCtx)
							}
						}
						return f.run(toolCtx, name, args...)
					}
					if args[0] == "unmount" {
						order = append(order, "unmount")
						if _, ok := toolCtx.Deadline(); !ok || toolCtx.Err() != nil {
							t.Errorf("unmount context = %v, want a live bounded context", toolCtx.Err())
						}
						if tc.cancelIn == "unmount" {
							end(toolCtx)
						}
						return nil, tc.unmountErr
					}
					return nil, nil
				}
				// Provisioning itself succeeds; only the cleanup crosses the end of the build.
				err := withAttachedDisk(ctx, run, openFakeDiskAttachment, disk, discardLogger(), func(string) error {
					return withMountedDataVolume(ctx, run, data, mnt, func() error { return nil })
				})
				if tc.unmountErr == nil && err != nil {
					t.Fatalf("disk cleanup error = %v, want nil after successful cleanup commands", err)
				}
				if tc.unmountErr != nil && (err == nil || !strings.Contains(err.Error(), tc.unmountErr.Error())) {
					t.Fatalf("disk cleanup error = %v, want the unmount error", err)
				}
				if got := strings.Join(order, ","); got != "unmount,detach" {
					t.Errorf("cleanup order = %q, want unmount,detach", got)
				}
				bootCalls := 0
				if err == nil {
					err = finishMacOSImage(ctx, dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS}, "", os.Remove, func() (string, error) {
						bootCalls++
						return "helper", nil
					})
				}
				if tc.unmountErr != nil {
					if err == nil || !strings.Contains(err.Error(), tc.unmountErr.Error()) {
						t.Fatalf("error = %v, want the unmount error", err)
					}
				} else if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				if bootCalls != 0 {
					t.Errorf("first boot calls = %d, want 0", bootCalls)
				}
			})
			if tc.installed {
				assertMacOSFixture(t, dir, "previous", "previous")
			} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("installed path after canceled build = %v, want os.ErrNotExist", err)
			}
		})
	}
}

func TestMacOSRestoreDownloadCleanup(t *testing.T) {
	t.Parallel()
	errUnlink := errors.New("injected unlink failure")
	for _, tt := range []struct {
		name string
		// download is true when the build downloaded the restore image into staging.
		download bool
		// remove replaces os.Remove; nil keeps os.Remove.
		remove  func(string) error
		wantErr error
		// wantRemoveCalls is the number of removal attempts.
		wantRemoveCalls int
	}{
		{name: "cleanup failure stops publication", download: true, remove: func(string) error { return errUnlink }, wantErr: errUnlink, wantRemoveCalls: 1},
		{name: "cleanup removes the download", download: true, wantRemoveCalls: 1},
		{name: "already removed download is ignored", download: true, remove: func(string) error { return os.ErrNotExist }, wantRemoveCalls: 1},
		{name: "explicit restore image needs no cleanup", download: false, remove: func(string) error { return errUnlink }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			const guestOS = ownsandv1.GuestOs_GUEST_OS_MACOS
			root := t.TempDir()
			dir := filepath.Join(root, images.MacOSDir)
			writeMacOSFixture(t, dir, "previous")
			if err := images.WriteMetadata(dir, images.Metadata{GuestOS: guestOS, GuestVersion: "previous"}); err != nil {
				t.Fatal(err)
			}
			previousMetadata, err := os.ReadFile(filepath.Join(dir, images.MetadataFile))
			if err != nil {
				t.Fatal(err)
			}
			operatorIPSW := filepath.Join(root, "operator.ipsw")
			if err := os.WriteFile(operatorIPSW, []byte("operator restore image"), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := Options{}
			if !tt.download {
				opts.IPSW = operatorIPSW
			}
			run := func(context.Context, string, ...string) ([]byte, error) {
				return []byte(emptyDiskInventory), nil
			}
			mountPoints := func() ([]string, error) { return nil, nil }
			removeCalls := 0
			var downloaded string
			err = withMacOSBuildDir(t.Context(), dir, opts, slog.Default(), run, mountPoints, func(build string) error {
				writeMacOSFixture(t, build, "staged")
				if tt.download {
					downloaded = filepath.Join(build, "restore.ipsw")
					if err := os.WriteFile(downloaded, []byte("downloaded restore image"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				remove := func(path string) error {
					removeCalls++
					if tt.remove == nil {
						return os.Remove(path)
					}
					err := tt.remove(path)
					if err == nil || errors.Is(err, os.ErrNotExist) {
						// The stand-in reports the download as gone, so make it so.
						if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
							t.Fatal(rerr)
						}
					}
					return err
				}
				return finishMacOSImage(t.Context(), dir, images.Metadata{GuestOS: guestOS}, downloaded, remove, func() (string, error) {
					return "staged-helper", nil
				})
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("build error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil && !strings.Contains(err.Error(), "restore.ipsw") {
				t.Errorf("build error %q does not name the downloaded restore image", err)
			}
			if removeCalls != tt.wantRemoveCalls {
				t.Errorf("removal attempts = %d, want %d", removeCalls, tt.wantRemoveCalls)
			}
			if _, err := os.Stat(images.BuildDir(dir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("staging after build = %v, want os.ErrNotExist", err)
			}
			if got, err := os.ReadFile(operatorIPSW); err != nil || string(got) != "operator restore image" {
				t.Errorf("operator IPSW = %q, %v", got, err)
			}
			if tt.wantErr != nil {
				assertMacOSFixture(t, dir, "previous", "previous")
				if got, err := os.ReadFile(filepath.Join(dir, images.MetadataFile)); err != nil || !bytes.Equal(got, previousMetadata) {
					t.Errorf("installed metadata changed: got %q, %v", got, err)
				}
				return
			}
			assertMacOSFixture(t, dir, "staged-helper", "staged")
			if _, err := os.Stat(filepath.Join(dir, "restore.ipsw")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("downloaded restore image in the installed image = %v, want os.ErrNotExist", err)
			}
		})
	}
}
