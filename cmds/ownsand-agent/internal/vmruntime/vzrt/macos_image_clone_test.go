// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// cloneMacOSImageWith copies one generation of the macOS base image in source
// into a private directory. The metadata read and every clone run inside one
// images.WithBaseImage callback, so a concurrent image publication cannot
// exchange the installed directory between two of them and split the copy
// across generations. clone copies one file (the darwin fixture passes
// unix.Clonefile; tests pass a copy). The captured metadata is written to the
// private copy afterwards, so the test edits only the private copy.
func cloneMacOSImageWith(t *testing.T, source string, clone func(src, dst string) error) (string, images.Metadata) {
	t.Helper()
	image := t.TempDir()
	meta, err := cloneMacOSImageGeneration(t.Context(), source, image, clone)
	if err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(image, meta); err != nil {
		t.Fatal(err)
	}
	return image, meta
}

// cloneMacOSImageGeneration reads the metadata of source and clones its three
// files into image under shared publication access. It returns an error
// instead of failing a test, so a test can run it on another goroutine.
func cloneMacOSImageGeneration(ctx context.Context, source, image string, clone func(src, dst string) error) (images.Metadata, error) {
	var meta images.Metadata
	err := images.WithBaseImage(ctx, source, ownsandv1.GuestOs_GUEST_OS_MACOS, func() error {
		var err error
		if meta, err = images.ReadMetadata(source); err != nil {
			return err
		}
		for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel} {
			if err := clone(filepath.Join(source, name), filepath.Join(image, name)); err != nil {
				return fmt.Errorf("clone base image file %s (set TMPDIR to the image's APFS volume): %w", name, err)
			}
		}
		return nil
	})
	return meta, err
}

// writeMacOSImage writes a complete small macOS image into dir. Every file
// carries the generation marker, so a copy that mixes generations is visible.
func writeMacOSImage(t *testing.T, dir, generation string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(dir, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, Source: generation}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(generation), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func requireMacOSImageGeneration(t *testing.T, dir, generation string) {
	t.Helper()
	meta, err := images.ReadMetadata(dir)
	if err != nil || meta.Source != generation {
		t.Fatalf("metadata of %s = %+v, %v; want generation %q", dir, meta, err, generation)
	}
	for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != generation {
			t.Fatalf("%s of %s = %q, %v; want generation %q", name, dir, got, err, generation)
		}
	}
}

func copyFileForTest(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}

// TestCloneMacOSImageKeepsOneGenerationDuringPublication pauses the clone after
// its first file and starts a publication of a new generation. The publication
// must wait for the clone, so the first copy holds only the old generation
// and a later copy holds only the new one.
func TestCloneMacOSImageKeepsOneGenerationDuringPublication(t *testing.T) {
	source := filepath.Join(t.TempDir(), images.MacOSDir)
	writeMacOSImage(t, source, "old")
	writeMacOSImage(t, images.BuildDir(source), "new")

	cloned := make(chan struct{})
	release := make(chan struct{})
	published := make(chan error, 1)
	firstCopy := t.TempDir()
	type cloneResult struct {
		meta images.Metadata
		err  error
	}
	cloneErr := make(chan cloneResult, 1)
	go func() {
		first := true
		meta, err := cloneMacOSImageGeneration(t.Context(), source, firstCopy, func(src, dst string) error {
			if err := copyFileForTest(src, dst); err != nil {
				return err
			}
			if first {
				first = false
				close(cloned)
				<-release
			}
			return nil
		})
		cloneErr <- cloneResult{meta, err}
	}()
	select {
	case <-cloned:
	case <-time.After(10 * time.Second):
		t.Fatal("the clone did not reach its first file")
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		published <- images.Install(ctx, source, ownsandv1.GuestOs_GUEST_OS_MACOS)
	}()
	// The publication needs exclusive access, so it must not finish while
	// the clone holds its shared access.
	select {
	case err := <-published:
		t.Fatalf("the publication finished while the clone was paused: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case res := <-cloneErr:
		if res.err != nil {
			t.Fatalf("clone: %v", res.err)
		}
		if err := images.WriteMetadata(firstCopy, res.meta); err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the clone did not finish")
	}
	select {
	case err := <-published:
		if err != nil {
			t.Fatalf("publication: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the publication did not finish after the clone")
	}
	requireMacOSImageGeneration(t, firstCopy, "old")
	second, meta := cloneMacOSImageWith(t, source, copyFileForTest)
	if meta.Source != "new" {
		t.Fatalf("metadata of the later clone = %+v, want generation new", meta)
	}
	requireMacOSImageGeneration(t, second, "new")
}
