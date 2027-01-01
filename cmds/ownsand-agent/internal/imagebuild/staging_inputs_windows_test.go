// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package imagebuild

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"golang.org/x/sys/windows"
)

// makeTestJunction creates a directory junction with cmd's mklink /J, which
// needs no elevation. Go reports the result as ModeIrregular.
func makeTestJunction(t *testing.T, target, junction string) string {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create directory junction: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(junction) })
	return junction
}

// A directory junction is a mount-point reparse point, not a symbolic link.
// The build clears staging before it reads the ISO, so a --iso path that
// reaches staging through a junction must stop the build with the ISO, the
// junction and their targets intact.
func TestWindowsStagingProtectsISOThroughJunction(t *testing.T) {
	t.Parallel()
	const contents = "windows iso"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		// path returns the --iso path from the staging directory, the
		// sibling backup directory and a directory outside both.
		path func(t *testing.T, staging, backup, outside string) string
		// source returns the prepared ISO that path must select.
		source   func(inside, backup, outside string) string
		rejected bool
	}{
		{"junction outside staging to staging", func(t *testing.T, staging, _, outside string) string {
			return filepath.Join(makeTestJunction(t, staging, filepath.Join(outside, "staging-junction")), "windows.iso")
		}, func(inside, _, _ string) string { return inside }, true},
		{"junction chain through a symbolic link to staging", func(t *testing.T, staging, _, outside string) string {
			link := stageTestLink(t, staging, filepath.Join(outside, "staging-link"))
			return filepath.Join(makeTestJunction(t, link, filepath.Join(outside, "chain-junction")), "windows.iso")
		}, func(inside, _, _ string) string { return inside }, true},
		{"junction inside staging to a sibling directory", func(t *testing.T, staging, backup, _ string) string {
			return filepath.Join(makeTestJunction(t, backup, filepath.Join(staging, "backup-junction")), "windows.iso")
		}, func(_, backup, _ string) string { return backup }, true},
		{"junction to an external directory", func(t *testing.T, _, _, outside string) string {
			external := filepath.Join(outside, "external")
			if err := os.MkdirAll(external, 0o700); err != nil {
				t.Fatal(err)
			}
			iso := filepath.Join(external, "windows.iso")
			if err := os.WriteFile(iso, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(makeTestJunction(t, external, filepath.Join(outside, "external-junction")), "windows.iso")
		}, func(_, _, outside string) string { return filepath.Join(outside, "external", "windows.iso") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			staging := filepath.Join(dir, "windows.build")
			inside := filepath.Join(staging, "windows.iso")
			backup := filepath.Join(dir, "windows.build-backup", "windows.iso")
			marker := filepath.Join(staging, "marker")
			outside := filepath.Join(dir, "outside")
			for file, data := range map[string]string{inside: contents, backup: contents, marker: stale} {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(outside, 0o700); err != nil {
				t.Fatal(err)
			}
			iso := tc.path(t, staging, filepath.Dir(backup), outside)
			seeded := tc.source(inside, backup, outside)
			selectedInfo, err := os.Stat(iso)
			if err != nil {
				t.Fatalf("stat selected ISO %q: %v", iso, err)
			}
			seededInfo, err := os.Stat(seeded)
			if err != nil {
				t.Fatalf("stat seeded ISO %q: %v", seeded, err)
			}
			if !os.SameFile(selectedInfo, seededInfo) {
				t.Fatalf("selected ISO %q does not refer to the seeded ISO %q", iso, seeded)
			}
			err = protectWindowsStagingInputs(filepath.Join(dir, images.WindowsDir), staging, iso, "")
			if !tc.rejected {
				if err != nil {
					t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", iso, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "--iso path") || !strings.Contains(err.Error(), "uses staging") ||
				!strings.Contains(err.Error(), strconv.Quote(iso)) {
				t.Fatalf("protectWindowsStagingInputs(%q) = %v, want the --iso uses-staging error", iso, err)
			}
			for file, expected := range map[string]string{inside: contents, backup: contents, iso: contents, marker: stale} {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
		})
	}
}

// Third-party reparse tags that no file system filter handles. Bit 29 marks a
// name surrogate and bit 28 lets a directory with the tag hold entries.
const (
	testSurrogateTag        = 0x20000042
	testNonLinkFileTag      = 0x00000042
	testNonLinkDirectoryTag = 0x10000042
)

// setTestReparsePoint writes reparse data to an existing entry, which needs no
// elevation for mount points and third-party tags. remove is the header that
// deletes the data again, so that t.TempDir can remove the entry.
func setTestReparsePoint(t *testing.T, path string, data, remove []byte) {
	t.Helper()
	control := func(code uint32, buffer []byte) error {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		var returned uint32
		return windows.DeviceIoControl(handle, code, &buffer[0], uint32(len(buffer)), nil, 0, &returned, nil)
	}
	if err := control(windows.FSCTL_SET_REPARSE_POINT, data); err != nil {
		t.Fatalf("set the reparse point %q: %v", path, err)
	}
	t.Cleanup(func() {
		if err := control(windows.FSCTL_DELETE_REPARSE_POINT, remove); err != nil {
			t.Errorf("delete the reparse point %q: %v", path, err)
		}
	})
}

func setTestTag(t *testing.T, path string, tag uint32) string {
	t.Helper()
	// REPARSE_GUID_DATA_BUFFER: tag, data length, reserved, GUID, data.
	data := make([]byte, 28)
	binary.LittleEndian.PutUint32(data, tag)
	binary.LittleEndian.PutUint16(data[4:], 4)
	data[8] = 1
	remove := append([]byte(nil), data[:24]...)
	binary.LittleEndian.PutUint16(remove[4:], 0)
	setTestReparsePoint(t, path, data, remove)
	return path
}

// setTestMountPoint makes a junction with a raw NT target, which mklink cannot
// write.
func setTestMountPoint(t *testing.T, junction, target string) string {
	t.Helper()
	if err := os.Mkdir(junction, 0o700); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16FromString(target)
	if err != nil {
		t.Fatal(err)
	}
	length := (len(name) - 1) * 2
	// Tag, data length, reserved, the offset and length of the substitute and
	// print names, and both NUL-terminated names (the print name is empty).
	data := make([]byte, 16+length+4)
	binary.LittleEndian.PutUint32(data, windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(data[4:], uint16(len(data)-8))
	binary.LittleEndian.PutUint16(data[10:], uint16(length))
	binary.LittleEndian.PutUint16(data[12:], uint16(length+2))
	for i, c := range name {
		binary.LittleEndian.PutUint16(data[16+i*2:], c)
	}
	remove := make([]byte, 8)
	binary.LittleEndian.PutUint32(remove, windows.IO_REPARSE_TAG_MOUNT_POINT)
	setTestReparsePoint(t, junction, data, remove)
	return junction
}

// ntDevicePath returns path with its drive letter replaced by the NT device
// name of the volume, such as \Device\HarddiskVolume3.
func ntDevicePath(t *testing.T, path string) string {
	t.Helper()
	drive, err := windows.UTF16PtrFromString(filepath.VolumeName(path))
	if err != nil {
		t.Fatal(err)
	}
	device := make([]uint16, windows.MAX_PATH)
	if _, err := windows.QueryDosDevice(drive, &device[0], uint32(len(device))); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(device) + path[len(filepath.VolumeName(path)):]
}

// The guard must stop before staging cleanup when it cannot tell where a
// reparse point leads, and must not stop at a reparse point that is not a link.
func TestWindowsStagingResolvesReparsePoints(t *testing.T) {
	t.Parallel()
	const contents = "windows iso"
	writeFile := func(t *testing.T, path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mkdir := func(t *testing.T, path string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, tc := range []struct {
		name string
		// path returns the --iso path from the staging directory and a
		// directory outside it.
		path func(t *testing.T, staging, outside string) string
		// wantError is a part of the expected error; empty accepts the path.
		wantError string
	}{
		{"junction with a device target", func(t *testing.T, staging, outside string) string {
			return filepath.Join(setTestMountPoint(t, filepath.Join(outside, "device"), ntDevicePath(t, staging)), "windows.iso")
		}, "cannot resolve the junction"},
		{"junction with a DosDevices target", func(t *testing.T, staging, outside string) string {
			return filepath.Join(setTestMountPoint(t, filepath.Join(outside, "dos-devices"), `\DosDevices\`+staging), "windows.iso")
		}, "cannot resolve the junction"},
		{"unknown link directory", func(t *testing.T, _, outside string) string {
			return filepath.Join(setTestTag(t, mkdir(t, filepath.Join(outside, "link")), testSurrogateTag), "windows.iso")
		}, "cannot resolve the link"},
		{"unknown link file", func(t *testing.T, _, outside string) string {
			return setTestTag(t, writeFile(t, filepath.Join(outside, "windows.iso")), testSurrogateTag)
		}, "cannot resolve the link"},
		{"junction to staging below a non-link reparse directory", func(t *testing.T, staging, outside string) string {
			// The tag needs an empty directory, so the junction comes after it.
			parent := mkdir(t, filepath.Join(outside, "placeholder"))
			setTestTag(t, parent, testNonLinkDirectoryTag)
			return filepath.Join(makeTestJunction(t, staging, filepath.Join(parent, "junction")), "windows.iso")
		}, "uses staging"},
		{"file below a non-link reparse directory", func(t *testing.T, _, outside string) string {
			parent := mkdir(t, filepath.Join(outside, "placeholder"))
			setTestTag(t, parent, testNonLinkDirectoryTag)
			return writeFile(t, filepath.Join(parent, "windows.iso"))
		}, ""},
		{"non-link reparse file", func(t *testing.T, _, outside string) string {
			return setTestTag(t, writeFile(t, filepath.Join(outside, "windows.iso")), testNonLinkFileTag)
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			staging := filepath.Join(dir, "windows.build")
			inside := writeFile(t, filepath.Join(staging, "windows.iso"))
			iso := tc.path(t, staging, mkdir(t, filepath.Join(dir, "outside")))
			err := protectWindowsStagingInputs(filepath.Join(dir, images.WindowsDir), staging, iso, "")
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", iso, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "--iso path") || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("protectWindowsStagingInputs(%q) = %v, want the --iso %q error", iso, err, tc.wantError)
			}
			if got, err := os.ReadFile(inside); err != nil || string(got) != contents {
				t.Errorf("read %q = %q, %v", inside, got, err)
			}
		})
	}
}
