// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// cloneMacOSImageWith copies one generation of the macOS base image in source
// into a private directory. The metadata read and every clone run inside one
// images.WithBaseImage callback, so a concurrent image publication cannot
// exchange the installed directory between two of them and split the copy
// across generations. The captured metadata is written to the private copy
// afterwards, so the test edits only the private copy.
func cloneMacOSImageWith(t *testing.T, source string, clone func(src, dst string) error) (string, images.Metadata) {
	t.Helper()
	image := t.TempDir()
	var meta images.Metadata
	err := images.WithBaseImage(t.Context(), source, ownsandv1.GuestOs_GUEST_OS_MACOS, func() error {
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
	if err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(image, meta); err != nil {
		t.Fatal(err)
	}
	return image, meta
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
	t.Parallel()
	testCloneMacOSImageKeepsOneGeneration(t, copyFileForTest)
}

func testCloneMacOSImageKeepsOneGeneration(t *testing.T, clone func(src, dst string) error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		source := filepath.Join(t.TempDir(), images.MacOSDir)
		writeMacOSImage(t, source, "old")
		writeMacOSImage(t, images.BuildDir(source), "new")

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		published := make(chan error, 1)
		firstCopy, original := cloneMacOSImageWith(t, source, func(src, dst string) error {
			if err := clone(src, dst); err != nil {
				return err
			}
			if filepath.Base(src) == images.MacOSDisk {
				go func() {
					published <- images.Install(ctx, source, ownsandv1.GuestOs_GUEST_OS_MACOS)
				}()
				// Wait until Install is blocked retrying the publication lock or
				// has finished. This keeps the clone paused after its first file.
				synctest.Wait()
				select {
				case err := <-published:
					t.Fatalf("publication finished while the clone held the image: %v", err)
				default:
				}
			}
			return nil
		})
		select {
		case err := <-published:
			if err != nil {
				t.Fatalf("publication: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("publication did not finish after the clone")
		}
		if original.Source != "old" {
			t.Fatalf("metadata returned by the first clone = %+v, want generation old", original)
		}
		requireMacOSImageGeneration(t, firstCopy, "old")

		secondCopy, meta := cloneMacOSImageWith(t, source, clone)
		if meta.Source != "new" {
			t.Fatalf("metadata returned by the later clone = %+v, want generation new", meta)
		}
		requireMacOSImageGeneration(t, secondCopy, "new")
		meta.Source = "private"
		if err := images.WriteMetadata(secondCopy, meta); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secondCopy, images.MacOSDisk), []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
		requireMacOSImageGeneration(t, source, "new")
	})
}
