// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const apfsListPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>Containers</key>
	<array>
		<dict>
			<key>ContainerReference</key><string>disk5</string>
			<key>PhysicalStores</key>
			<array><dict><key>DeviceIdentifier</key><string>disk4s2</string></dict></array>
			<key>Volumes</key>
			<array>
				<dict>
					<key>DeviceIdentifier</key><string>disk5s1</string>
					<key>Name</key><string>Macintosh HD - Data</string>
					<key>Roles</key><array><string>Data</string></array>
				</dict>
			</array>
		</dict>
	</array>
</dict>
</plist>
`

// The stand-in converters replace plutil. The blocking one reports that it
// started and then runs until the build context kills it.
const (
	blockingConverter = "#!/bin/sh\n: > \"$CONVERTER_STARTED\"\nexec /bin/sleep 60\n"
	failingConverter  = "#!/bin/sh\necho 'conversion failed' >&2\nexit 3\n"
)

// expiringContext is a build context whose deadline passes when the test
// closes done, so a deadline during the conversion does not depend on timing.
type expiringContext struct {
	context.Context
	done chan struct{}
}

func (c expiringContext) Done() <-chan struct{} { return c.done }

func (c expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// useConverter installs a stand-in converter and returns the file that the
// blocking converter creates when it starts.
func useConverter(t *testing.T, script string) (started string) {
	t.Helper()
	dir := t.TempDir()
	converter := filepath.Join(dir, "plutil")
	if err := os.WriteFile(converter, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	started = filepath.Join(dir, "started")
	t.Setenv("CONVERTER_STARTED", started)
	original := plutilPath
	t.Cleanup(func() { plutilPath = original })
	plutilPath = converter
	return started
}

// plistHost stands in for hdiutil and diskutil around disk provisioning.
type plistHost struct {
	t         *testing.T
	disk      string
	attached  bool
	detachErr error
	commands  []string
}

func (h *plistHost) run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	h.commands = append(h.commands, args[0])
	switch args[0] {
	case "attach":
		h.attached = true
		return []byte(attachPlist), nil
	case "info":
		if h.attached {
			return []byte(diskInfoPlist(h.disk, "/dev/disk4")), nil
		}
		return []byte(diskInfoPlistEntries()), nil
	case "detach":
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			h.t.Errorf("detach context = %v, want a live bounded context", ctx.Err())
		}
		if h.detachErr == nil {
			h.attached = false
		}
		return nil, h.detachErr
	case "apfs":
		return []byte(apfsListPlist), nil
	}
	h.t.Errorf("unexpected host tool call %q after the conversion failed", args)
	return nil, errors.New("unexpected host tool call")
}

// buildThroughProvisioning runs disk provisioning and publication in a staging
// directory in the order of buildAndInstallMacOS, over an installed image, and
// checks that the failed build keeps that image and never starts a first boot.
func buildThroughProvisioning(ctx context.Context, t *testing.T, host *plistHost) (staging string, err error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), images.MacOSDir)
	writeMacOSFixture(t, dir, "previous")
	if err := images.WriteMetadata(dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, GuestVersion: "previous"}); err != nil {
		t.Fatal(err)
	}
	originalRunner, originalOpen := runTool, openDiskForDetach
	t.Cleanup(func() { runTool, openDiskForDetach = originalRunner, originalOpen })
	runTool = host.run
	openDiskForDetach = openFakeDiskAttachment
	bootCalls := 0
	noMounts := func() ([]string, error) { return nil, nil }
	err = withMacOSBuildDir(ctx, dir, Options{}, discardLogger(), host.run, noMounts, func(build string) error {
		host.disk = filepath.Join(build, images.MacOSDisk)
		if err := os.WriteFile(host.disk, nil, 0o600); err != nil {
			return err
		}
		if err := provisionMacOSDisk(ctx, build, host.disk, "", discardLogger()); err != nil {
			return err
		}
		return finishMacOSImage(ctx, dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS}, "", os.Remove, func() (string, error) {
			bootCalls++
			return "helper", nil
		})
	})
	if bootCalls != 0 {
		t.Errorf("first boot calls = %d, want 0", bootCalls)
	}
	assertMacOSFixture(t, dir, "previous", "previous")
	if !slices.Contains(host.commands, "detach") {
		t.Errorf("host tool calls = %q, want a detach", host.commands)
	}
	return images.BuildDir(dir), err
}

//nolint:paralleltest // Not parallel: the test replaces the package-level runTool and plutilPath seams.
func TestPlistConversionInterruptedByBuildContext(t *testing.T) { //nolint:paralleltest // Not parallel: useConverter changes the process environment.
	detachErr := errors.New("resource busy")
	for _, tc := range []struct {
		name      string
		deadline  bool
		detachErr error
		want      error
	}{
		{name: "canceled", want: context.Canceled},
		{name: "deadline exceeded", deadline: true, want: context.DeadlineExceeded},
		{name: "canceled and detach fails", detachErr: detachErr, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := useConverter(t, blockingConverter)
			var ctx context.Context
			var end func()
			if tc.deadline {
				expiring := expiringContext{Context: t.Context(), done: make(chan struct{})}
				ctx, end = expiring, func() { close(expiring.done) }
			} else {
				ctx, end = context.WithCancel(t.Context())
			}
			stop, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				for {
					if _, err := os.Stat(started); err == nil {
						end()
						return
					}
					select {
					case <-stop:
						return
					case <-time.After(10 * time.Millisecond):
					}
				}
			}()
			host := &plistHost{t: t, detachErr: tc.detachErr}
			staging, err := buildThroughProvisioning(ctx, t, host)
			close(stop)
			<-stopped

			if _, statErr := os.Stat(started); statErr != nil {
				t.Fatalf("the converter did not start: %v (build error %v)", statErr, err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("build error = %v, want %v", err, tc.want)
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || !strings.Contains(err.Error(), "plutil: ") {
				t.Errorf("build error = %v, want the converter failure too", err)
			}
			if tc.detachErr == nil {
				if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("staging after a confirmed detach = %v, want os.ErrNotExist", err)
				}
				return
			}
			if !errors.Is(err, errDiskDetachUnconfirmed) || !errors.Is(err, tc.detachErr) {
				t.Errorf("build error = %v, want the unconfirmed detach and its cause", err)
			}
			if _, err := os.Stat(staging); err != nil {
				t.Errorf("staging after an unconfirmed detach = %v, want it kept", err)
			}
		})
	}
}

//nolint:paralleltest // Not parallel: the test replaces the package-level runTool and plutilPath seams.
func TestPlistConversionCanceledBeforeStart(t *testing.T) { //nolint:paralleltest // Not parallel: useConverter changes the process environment.
	started := useConverter(t, blockingConverter)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := buildThroughProvisioning(ctx, t, &plistHost{t: t})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("build error = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(started); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("converter start = %v, want the converter not to start", err)
	}
}

//nolint:paralleltest // Not parallel: the test replaces the package-level runTool and plutilPath seams.
func TestPlistConversionFailureWithActiveContext(t *testing.T) { //nolint:paralleltest // Not parallel: useConverter changes the process environment.
	useConverter(t, failingConverter)
	_, err := buildThroughProvisioning(t.Context(), t, &plistHost{t: t})
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 || !strings.Contains(err.Error(), "plutil: exit status 3") {
		t.Fatalf("build error = %v, want the converter exit status", err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("build error = %v, want no context error", err)
	}
}

// TestPlistConversionWithPlutil runs the real converter of the host.
//
//nolint:paralleltest // Not parallel: the test replaces the package-level runTool seam.
func TestPlistConversionWithPlutil(t *testing.T) { //nolint:paralleltest // Not parallel: replaces runTool.
	original := runTool
	t.Cleanup(func() { runTool = original })
	runTool = func(context.Context, string, ...string) ([]byte, error) { return []byte(apfsListPlist), nil }
	data, err := dataVolume(t.Context(), "disk4")
	if err != nil || data != "disk5s1" {
		t.Fatalf("dataVolume = %q, %v, want disk5s1", data, err)
	}
}
