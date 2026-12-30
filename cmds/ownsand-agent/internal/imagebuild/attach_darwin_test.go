// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestMacOSDetachHelperRejectsNonDevice(t *testing.T) {
	t.Parallel()
	file, err := os.Open(stagedDisk(t))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var unmounts [][]string
	disk := macOSDiskAttachment{File: file, dev: "/dev/disk4", run: func(_ context.Context, tool string, args ...string) ([]byte, error) {
		if tool != diskutilPath {
			t.Fatalf("unmount tool = %q, want %q", tool, diskutilPath)
		}
		unmounts = append(unmounts, args)
		return nil, nil
	}}
	for _, force := range []bool{false, true} {
		err := disk.detach(t.Context(), force)
		if err == nil || !strings.Contains(err.Error(), "disk eject requires an inherited raw device descriptor") {
			t.Fatalf("detach with force=%t returned %v, want rejection of the synthetic file descriptor", force, err)
		}
	}
	want := [][]string{{"unmountDisk", "/dev/disk4"}, {"unmountDisk", "force", "/dev/disk4"}}
	if !reflect.DeepEqual(unmounts, want) {
		t.Fatalf("unmount calls = %v, want %v", unmounts, want)
	}
}
