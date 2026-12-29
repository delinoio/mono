// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"connectrpc.com/connect"
)

// replacePath reserves dest, moves staged to it and releases the
// reservation. It lets a test run one publication without a download.
func replacePath(ctx context.Context, staged, dest string, rename func(string, string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	reservation, err := reserveDownloadDestination(ctx, dest)
	if err != nil {
		return "", err
	}
	defer reservation.release()
	return replacePathReserved(ctx, staged, dest, rename)
}

func TestDownloadDestinationCaseCollision(t *testing.T) {
	t.Parallel()
	const first, second = "Report.txt", "report.txt"
	probe := t.TempDir()
	caseSensitive := caseSensitiveDir(t, probe)
	t.Logf("the destination volume is case-sensitive: %t", caseSensitive)
	firstEntry := &tar.Header{Name: first, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}
	secondEntry := &tar.Header{Name: second, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, firstEntry, secondEntry)
			if !caseSensitive {
				checkArchiveCollision(t, dest, result, err, existing, first, second)
				return
			}
			if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 3 {
				t.Fatalf("case-distinct download = %+v, %v", result, err)
			}
			checkDownloadedFiles(t, dest, []string{first, second}, []string{"x", "xx"})
		})
	}
}

func TestDownloadDestinationNormalizationCollision(t *testing.T) {
	t.Parallel()
	const nfc, nfd = "caf\u00e9", "cafe\u0301"
	parent := t.TempDir()
	probe := filepath.Join(parent, "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(probe, nfc), []byte("probe"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(probe, nfd))
	aliases := err == nil
	if aliases && string(body) != "probe" || !aliases && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("filesystem normalization probe = %q, %v", body, err)
	}
	t.Logf("the staging volume aliases %+q and %+q: %t", nfc, nfd, aliases)

	for _, tc := range []struct {
		name              string
		paths, diagnostic [2]string
	}{
		{name: "leaf", paths: [2]string{nfc + ".txt", nfd + ".txt"}},
		{name: "parent", paths: [2]string{nfc + "/out.txt", nfd + "/out.txt"}},
		{
			name:       "parent-only",
			paths:      [2]string{nfc + "/left.txt", nfd + "/right.txt"},
			diagnostic: [2]string{nfc, nfd},
		},
	} {
		for _, order := range [][2]int{{0, 1}, {1, 0}} {
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/first=%d/existing=%t", tc.name, order[0], existing), func(t *testing.T) {
					var archive bytes.Buffer
					tw := tar.NewWriter(&archive)
					bodies := [2]string{"first", "second"}
					for _, i := range order {
						if err := tw.WriteHeader(&tar.Header{
							Name: tc.paths[i], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(bodies[i])),
						}); err != nil {
							t.Fatal(err)
						}
						if _, err := io.WriteString(tw, bodies[i]); err != nil {
							t.Fatal(err)
						}
					}
					if err := tw.Close(); err != nil {
						t.Fatal(err)
					}
					dest, result, err := downloadCollisionFixture(t, t.TempDir(), existing, archive.Bytes())
					if aliases {
						names := tc.diagnostic
						if names[0] == "" {
							names = tc.paths
						}
						checkArchiveCollision(t, dest, result, err, existing, names[order[0]], names[order[1]])
						return
					}
					if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 11 {
						t.Fatalf("normalization-distinct download = %+v, %v", result, err)
					}
					if tc.name == "leaf" {
						checkDownloadedFiles(t, dest, []string{tc.paths[1], tc.paths[0]}, []string{bodies[1], bodies[0]})
						return
					}
					dirs, err := os.ReadDir(dest)
					if err != nil || len(dirs) != 2 || dirs[0].Name() != nfd || dirs[1].Name() != nfc {
						t.Fatalf("downloaded directories = %v, %v, want %+q and %+q", dirs, err, nfd, nfc)
					}
					for i, name := range tc.paths {
						checkDownloadedFiles(t, filepath.Join(dest, filepath.Dir(name)), []string{filepath.Base(name)}, []string{bodies[i]})
					}
				})
			}
		}
	}
}

func TestDownloadDestinationHardLinkCaseCollision(t *testing.T) {
	t.Parallel()
	const anchor, first, second = "anchor.txt", "Report.txt", "report.txt"
	parent := t.TempDir()
	probeDir := filepath.Join(parent, "probe")
	if err := os.Mkdir(probeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(probeDir, first), []byte("r"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasContents, err := os.ReadFile(filepath.Join(probeDir, second))
	aliases := err == nil
	if aliases && string(aliasContents) != "r" || !aliases && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("filesystem case probe = %q, %v", aliasContents, err)
	}
	t.Logf("the destination volume aliases %q and %q: %t", first, second, aliases)
	linkErr := os.Link(filepath.Join(probeDir, first), filepath.Join(probeDir, "link.txt"))

	type entry struct{ name, body, target string }
	firstFile := entry{name: first, body: "r"}
	secondFile := entry{name: second, body: "s"}
	firstLink := entry{name: first, body: "a", target: anchor}
	secondLink := entry{name: second, body: "a", target: anchor}

	for _, tc := range []struct {
		name          string
		first, second entry
		forceCopy     bool
	}{
		{name: "regular-regular", first: firstFile, second: secondFile},
		{name: "regular-link", first: firstFile, second: secondLink},
		{name: "link-regular", first: firstLink, second: secondFile},
		{name: "link-link", first: firstLink, second: secondLink},
		{name: "regular-link-copy", first: firstFile, second: secondLink, forceCopy: true},
		{name: "link-copy-regular", first: firstLink, second: secondFile, forceCopy: true},
		{name: "link-copy-link-copy", first: firstLink, second: secondLink, forceCopy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.forceCopy && linkErr != nil && (tc.first.target != "" || tc.second.target != "") {
				t.Skipf("this destination volume does not support hard links: %v", linkErr)
			}

			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			var wantBytes int64
			for _, file := range []entry{{name: anchor, body: "a"}, tc.first, tc.second} {
				body := file.body
				hdr := &tar.Header{Name: file.name, Typeflag: tar.TypeReg, Mode: 0o644}
				if file.target != "" {
					hdr.Typeflag = tar.TypeLink
					hdr.Linkname = file.target
					body = ""
				}
				hdr.Size = int64(len(body))
				if err := tw.WriteHeader(hdr); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte(body)); err != nil {
					t.Fatal(err)
				}
				if file.target == "" || tc.forceCopy {
					wantBytes += int64(len(file.body))
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
					size := int64(archive.Len())
					fake := &scriptedDownloadSession{probe: fmt.Sprintf("dir %d", size), chunks: [][]byte{archive.Bytes()}, endSize: size}
					client := newScriptedDownloadClient(t, fake)
					dest := filepath.Join(parent, "result-"+tc.name+fmt.Sprint(existing))
					if existing {
						if err := os.Mkdir(dest, 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dest, "keep.txt"), []byte("old"), 0o644); err != nil {
							t.Fatal(err)
						}
					}

					params := DownloadParams{OrganizationID: "org", DevSessionID: "session", GuestPath: "out", LocalPath: dest}
					download := client.Download
					if tc.forceCopy {
						extractor := archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: func(*os.Root, string, string) error {
							return errors.ErrUnsupported
						}}
						download = func(ctx context.Context, p DownloadParams) (*DownloadResult, error) {
							return client.download(ctx, p, downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit}, extractor)
						}
					}
					res, err := download(t.Context(), params)
					if aliases {
						if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
							!strings.Contains(err.Error(), first) || !strings.Contains(err.Error(), second) {
							t.Fatalf("case collision = %+v, %v", res, err)
						}
						if existing {
							checkDownloadedFiles(t, dest, []string{"keep.txt"}, []string{"old"})
						} else if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("failed download changed absent destination: %v", err)
						}
					} else {
						if err != nil || res == nil || !res.Directory || res.Files != 3 || res.Bytes != wantBytes {
							t.Fatalf("case-distinct download = %+v, %v, want 3 files and %d bytes", res, err, wantBytes)
						}
						checkDownloadedFiles(t, dest, []string{first, anchor, second}, []string{tc.first.body, "a", tc.second.body})
					}

					checkDownloadCleanup(t, parent, fake)
				})
			}
		})
	}
}

func TestDownloadArchiveSeparatorCollision(t *testing.T) {
	t.Parallel()
	const first, second = "folder/report.txt", `./folder\report.txt`
	slashPath, backslashPath := filepath.FromSlash(first), filepath.FromSlash(strings.TrimPrefix(second, "./"))
	aliases := slashPath == backslashPath
	t.Logf("the host maps %q and %q to the same path: %t", first, second, aliases)
	firstEntry := &tar.Header{Name: first, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}
	secondEntry := &tar.Header{Name: second, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	for _, order := range [][]*tar.Header{{firstEntry, secondEntry}, {secondEntry, firstEntry}} {
		t.Run(fmt.Sprintf("first-size=%d", order[0].Size), func(t *testing.T) {
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
					parent := t.TempDir()
					dest, result, err := downloadCaseArchive(t, parent, existing, order...)
					if aliases {
						checkArchiveCollision(t, dest, result, err, existing, order[0].Name, order[1].Name)
						return
					}
					if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 3 {
						t.Fatalf("separator-distinct download = %+v, %v", result, err)
					}
					if data, err := os.ReadFile(filepath.Join(dest, backslashPath)); err != nil || string(data) != "xx" {
						t.Fatalf("literal backslash path = %q, %v, want %q", data, err, "xx")
					}
					checkDownloadedFiles(t, filepath.Join(dest, "folder"), []string{"report.txt"}, []string{"x"})
				})
			}
		})
	}
}

// TestDownloadArchiveMixedSeparatorCollision covers a regular file and a
// symbolic link whose archive names differ only in separator spelling. They map
// to one local path only on a host that converts a backslash to a separator.
func TestDownloadArchiveMixedSeparatorCollision(t *testing.T) {
	t.Parallel()
	const slashName, backslashName, target = "dir/entry", `dir\entry`, "anchor.txt"
	aliases := filepath.FromSlash(slashName) == filepath.FromSlash(backslashName)
	probe := t.TempDir()
	linkErr := os.Symlink("probe", filepath.Join(probe, "link"))
	t.Logf("the host maps %q and %q to the same path: %t. The process can create a symlink: %t", slashName, backslashName, aliases, linkErr == nil)
	if !aliases {
		t.Skip("this host keeps a backslash in an entry name")
	}
	if linkErr != nil {
		t.Skipf("a staged symlink is required: %v", linkErr)
	}

	anchor := &tar.Header{Name: target, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}
	file := &tar.Header{Name: backslashName, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	symlink := &tar.Header{Name: slashName, Typeflag: tar.TypeSymlink, Linkname: target}
	for _, order := range [][2]*tar.Header{{file, symlink}, {symlink, file}} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("first=%s/existing=%t", order[0].Name, existing), func(t *testing.T) {
				dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, anchor, order[0], order[1])
				checkArchiveCollision(t, dest, result, err, existing, order[0].Name, order[1].Name)
			})
		}
	}

	t.Run("repeated-name", func(t *testing.T) {
		replacement := &tar.Header{Name: "./" + slashName, Typeflag: tar.TypeSymlink, Linkname: target}
		first := &tar.Header{Name: slashName, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
		dest, result, err := downloadCaseArchive(t, t.TempDir(), true, anchor, first, replacement)
		if err != nil || result == nil || len(result.Warnings) != 0 {
			t.Fatalf("repeated name download = %+v, %v", result, err)
		}
		if got, err := os.Readlink(filepath.Join(dest, filepath.FromSlash(slashName))); err != nil || got != target {
			t.Fatalf("symbolic link = %q, %v, want %q", got, err, target)
		}
	})
}

func TestDownloadArchiveCollisionBelowAliasedDirectory(t *testing.T) {
	t.Parallel()
	const first, second = "./Reports/output.txt", "./reports/output.txt"
	const firstDir, secondDir = "Reports", "reports"
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			parent := t.TempDir()
			caseSensitive := caseSensitiveDir(t, parent)
			dest, result, err := downloadCaseArchive(t, parent, existing,
				&tar.Header{Name: first, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
				&tar.Header{Name: second, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
			)
			if !caseSensitive {
				checkArchiveCollision(t, dest, result, err, existing, first, second)
				return
			}
			if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 3 {
				t.Fatalf("case-distinct download = %+v, %v", result, err)
			}
			checkDownloadedFiles(t, filepath.Join(dest, firstDir), []string{"output.txt"}, []string{"x"})
			checkDownloadedFiles(t, filepath.Join(dest, secondDir), []string{"output.txt"}, []string{"xx"})
		})
	}
}

func TestDownloadArchiveMixedCaseCollision(t *testing.T) {
	t.Parallel()
	const regular, link, target = "Report.txt", "report.txt", "anchor.txt"
	parent := t.TempDir()
	probe := filepath.Join(parent, "probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	caseSensitive := caseSensitiveDir(t, probe)
	linkErr := os.Symlink("case", filepath.Join(probe, "link"))
	t.Logf("the destination volume is case-sensitive: %t. The process can create a symlink: %t", caseSensitive, linkErr == nil)

	anchor := &tar.Header{Name: target, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}
	file := &tar.Header{Name: regular, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	symlink := &tar.Header{Name: link, Typeflag: tar.TypeSymlink, Linkname: target}
	for _, tc := range []struct {
		name  string
		order []*tar.Header
	}{
		{name: "regular-first", order: []*tar.Header{anchor, file, symlink}},
		{name: "symlink-first", order: []*tar.Header{anchor, symlink, file}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if linkErr != nil && tc.order[1] == symlink {
				t.Skipf("a staged symlink is required: %v", linkErr)
			}
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
					dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, tc.order...)
					if !caseSensitive {
						checkArchiveCollision(t, dest, result, err, existing, tc.order[1].Name, tc.order[2].Name)
						return
					}
					if linkErr != nil {
						checkArchiveLinkWarning(t, dest, result, err, link)
						return
					}
					if err != nil || result == nil || !result.Directory || result.Files != 3 || result.Bytes != 3 || len(result.Warnings) != 0 {
						t.Fatalf("case-distinct mixed download = %+v, %v", result, err)
					}
					checkDownloadedFiles(t, dest, []string{regular, target, link}, []string{"xx", "x", "x"})
					if got, err := os.Readlink(filepath.Join(dest, link)); err != nil || got != target {
						t.Fatalf("symlink target = %q, %v, want %q", got, err, target)
					}
				})
			}
		})
	}

	t.Run("noncolliding-symlink-without-privileges", func(t *testing.T) {
		if linkErr == nil {
			t.Skip("the process can create symbolic links")
		}
		noncolliding := &tar.Header{Name: "shortcut.txt", Typeflag: tar.TypeSymlink, Linkname: target}
		dest, result, err := downloadCaseArchive(t, t.TempDir(), true, anchor, file, noncolliding)
		checkArchiveLinkWarning(t, dest, result, err, noncolliding.Name)
	})
}

func TestDownloadArchiveMixedParentAliasCollision(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, dir, parentLink string }{
		{"case", "folder", "Folder"},
		{"normalization", "caf\u00e9", "cafe\u0301"},
	} {
		t.Run(test.name, func(t *testing.T) {
			probe := t.TempDir()
			if err := os.Mkdir(filepath.Join(probe, test.dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(probe, test.parentLink)); err == nil {
				t.Skip("this fixture uses a separately named parent symlink")
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := os.Symlink(test.dir, filepath.Join(probe, test.parentLink)); err != nil {
				t.Skipf("this destination does not support symbolic links: %v", err)
			}

			dir := &tar.Header{Name: test.dir + "/", Typeflag: tar.TypeDir, Mode: 0o755}
			parentLink := &tar.Header{Name: test.parentLink, Typeflag: tar.TypeSymlink, Linkname: test.dir}
			anchor := &tar.Header{Name: test.dir + "/anchor.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
			file := &tar.Header{Name: test.dir + "/report.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}
			link := &tar.Header{Name: test.parentLink + "/report.txt", Typeflag: tar.TypeSymlink, Linkname: "anchor.txt"}
			for _, order := range [][]*tar.Header{{file, link}, {link, file}} {
				t.Run(order[0].Name, func(t *testing.T) {
					dest, result, err := downloadCaseArchive(t, t.TempDir(), true, dir, parentLink, anchor, order[0], order[1])
					checkArchiveCollision(t, dest, result, err, true, order[0].Name, order[1].Name)
				})
			}
		})
	}
}

func TestDownloadDestinationSymlinkCaseCollision(t *testing.T) {
	t.Parallel()

	const firstTarget, secondTarget = "first.txt", "second.txt"
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, firstTarget), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(firstTarget, filepath.Join(probe, "probe-link")); err != nil {
		t.Skipf("this destination does not support symbolic links: %v", err)
	}
	caseSensitive := caseSensitiveDir(t, probe)
	t.Logf("the destination volume is case-sensitive: %t", caseSensitive)

	firstFile := &tar.Header{Name: firstTarget, Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}
	secondFile := &tar.Header{Name: secondTarget, Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}
	firstLink := &tar.Header{Name: "Report-Link", Typeflag: tar.TypeSymlink, Linkname: firstTarget}
	secondLink := &tar.Header{Name: "report-link", Typeflag: tar.TypeSymlink, Linkname: secondTarget}
	for _, order := range [][2]*tar.Header{{firstLink, secondLink}, {secondLink, firstLink}} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("first=%s/existing=%t", order[0].Name, existing), func(t *testing.T) {
				dest, result, err := downloadCaseArchive(t, t.TempDir(), existing, firstFile, secondFile, order[0], order[1])
				if !caseSensitive {
					checkArchiveCollision(t, dest, result, err, existing, order[0].Name, order[1].Name)
					return
				}
				if err != nil || result == nil || !result.Directory || result.Files != 4 || len(result.Warnings) != 0 {
					t.Fatalf("case-distinct symbolic link download = %+v, %v", result, err)
				}
				for _, link := range order {
					if got, err := os.Readlink(filepath.Join(dest, link.Name)); err != nil || got != link.Linkname {
						t.Errorf("symbolic link %q = %q, %v, want %q", link.Name, got, err, link.Linkname)
					}
				}
			})
		}
	}

	t.Run("repeated-normalized-name", func(t *testing.T) {
		replacement := &tar.Header{Name: "./" + firstLink.Name, Typeflag: tar.TypeSymlink, Linkname: secondTarget}
		dest, result, err := downloadCaseArchive(t, t.TempDir(), true, firstFile, secondFile, firstLink, replacement)
		if err != nil || result == nil || len(result.Warnings) != 0 {
			t.Fatalf("repeated symbolic link download = %+v, %v", result, err)
		}
		if got, err := os.Readlink(filepath.Join(dest, firstLink.Name)); err != nil || got != secondTarget {
			t.Fatalf("symbolic link %q = %q, %v, want %q", firstLink.Name, got, err, secondTarget)
		}
	})
}

func downloadCaseArchive(t *testing.T, parent string, existing bool, entries ...*tar.Header) (string, *DownloadResult, error) {
	t.Helper()
	body, err := io.ReadAll(tarOf(t, entries...))
	if err != nil {
		t.Fatal(err)
	}
	return downloadCollisionFixture(t, parent, existing, body)
}

func downloadCollisionFixture(t *testing.T, parent string, existing bool, body []byte) (string, *DownloadResult, error) {
	t.Helper()
	return downloadCollisionFixtureWith(t, parent, existing, body,
		archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link})
}

// downloadCollisionFixtureWith downloads body through extractor, so that a test
// can replace the local symlink creation.
func downloadCollisionFixtureWith(t *testing.T, parent string, existing bool, body []byte, extractor archiveExtractor) (string, *DownloadResult, error) {
	t.Helper()
	fake := &scriptedDownloadSession{probe: fmt.Sprintf("dir %d", len(body)), chunks: [][]byte{body}, endSize: int64(len(body))}
	client := newScriptedDownloadClient(t, fake)
	dest := filepath.Join(parent, "result")
	if existing {
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "keep.txt"), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := client.download(t.Context(), DownloadParams{OrganizationID: "org", DevSessionID: "session", GuestPath: "out", LocalPath: dest},
		downloadLimits{file: DownloadFileLimit, total: DownloadTotalLimit}, extractor)
	checkDownloadCleanup(t, parent, fake)
	return dest, result, err
}

func checkArchiveCollision(t *testing.T, dest string, result *DownloadResult, err error, existing bool, earlier, later string) {
	t.Helper()
	want := fmt.Sprintf("the archive entries %+q and %+q conflict", earlier, later)
	if result != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
		t.Fatalf("archive download = %+v, %v, want failed_precondition with %q", result, err, want)
	}
	if existing {
		checkDownloadedFiles(t, dest, []string{"keep.txt"}, []string{"old"})
	} else if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed download changed absent destination: %v", err)
	}
}

func TestDownloadDirectoryCaseCollision(t *testing.T) {
	t.Parallel()
	const first, second = "Reports", "reports"
	parent := t.TempDir()
	probe := filepath.Join(parent, "probe")
	if err := os.MkdirAll(filepath.Join(probe, first), 0o755); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(filepath.Join(probe, first))
	if err != nil {
		t.Fatal(err)
	}
	alternate, err := os.Stat(filepath.Join(probe, second))
	aliases := err == nil && os.SameFile(original, alternate)
	if !aliases && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected directory case probe result: %v", err)
	}
	t.Logf("the staging volume aliases %q and %q: %t", first, second, aliases)

	for _, tc := range []struct {
		name     string
		prefix   string
		explicit bool
	}{
		{name: "explicit", explicit: true},
		{name: "implicit", prefix: "nested/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			firstDir, secondDir := tc.prefix+first, tc.prefix+second
			left := &tar.Header{Typeflag: tar.TypeReg, Name: "./" + firstDir + "/left.txt", Mode: 0o644, Size: 1}
			right := &tar.Header{Typeflag: tar.TypeReg, Name: "./" + secondDir + "/right.txt", Mode: 0o644, Size: 2}
			entries := []*tar.Header{left, right}
			if tc.explicit {
				entries = []*tar.Header{
					{Typeflag: tar.TypeDir, Name: "./" + firstDir + "/", Mode: 0o755},
					left,
					{Typeflag: tar.TypeDir, Name: "./" + secondDir + "/", Mode: 0o755},
					right,
				}
			}
			chunk, err := io.ReadAll(tarOf(t, entries...))
			if err != nil {
				t.Fatal(err)
			}
			size := int64(len(chunk))
			fake := &scriptedDownloadSession{probe: fmt.Sprintf("dir %d", size), chunks: [][]byte{chunk}, endSize: size}
			client := newScriptedDownloadClient(t, fake)

			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
					dest := filepath.Join(parent, fmt.Sprintf("%s-%t", tc.name, existing))
					if existing {
						if err := os.Mkdir(dest, 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dest, "keep.txt"), []byte("old"), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					res, err := client.Download(t.Context(), DownloadParams{
						OrganizationID: "org", DevSessionID: "session", GuestPath: "out", LocalPath: dest,
					})
					if aliases {
						if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
							!strings.Contains(err.Error(), fmt.Sprintf("%q", firstDir)) ||
							!strings.Contains(err.Error(), fmt.Sprintf("%q", secondDir)) {
							t.Fatalf("directory collision = %+v, %v", res, err)
						}
						if existing {
							checkDownloadedFiles(t, dest, []string{"keep.txt"}, []string{"old"})
						} else if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("failed download changed absent destination: %v", err)
						}
					} else {
						if err != nil || res == nil || !res.Directory || res.Files != 2 || res.Bytes != 3 {
							t.Fatalf("case-distinct directory download = %+v, %v", res, err)
						}
						dirs, err := os.ReadDir(filepath.Join(dest, tc.prefix))
						if err != nil || len(dirs) != 2 || dirs[0].Name() != first || dirs[1].Name() != second {
							t.Fatalf("downloaded directories = %v, %v", dirs, err)
						}
						checkDownloadedFiles(t, filepath.Join(dest, firstDir), []string{"left.txt"}, []string{"x"})
						checkDownloadedFiles(t, filepath.Join(dest, secondDir), []string{"right.txt"}, []string{"xx"})
					}
					checkDownloadCleanup(t, parent, fake)
				})
			}
		})
	}
}

func TestDownloadDirectorySeparatorCollision(t *testing.T) {
	t.Parallel()
	const slashDir, backslashDir = "outer/inner", `outer\inner`
	aliases := filepath.FromSlash(slashDir) == filepath.FromSlash(backslashDir)
	t.Logf("the local path rules alias %+q and %+q: %t", slashDir, backslashDir, aliases)

	left := &tar.Header{Name: "./" + slashDir + "/left.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
	anchor := &tar.Header{Name: "anchor.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}
	linkTarget := &tar.Header{Name: backslashDir + "/target.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}
	for _, tc := range []struct {
		name     string
		explicit bool
		right    *tar.Header
		prefix   []*tar.Header
		suffix   []*tar.Header
	}{
		{
			name:     "explicit",
			explicit: true,
			right:    &tar.Header{Name: backslashDir + "/right.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		},
		{
			name:  "implicit-regular",
			right: &tar.Header{Name: backslashDir + "/right.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		},
		{
			name:   "implicit-hard-link",
			right:  &tar.Header{Name: backslashDir + "/right.txt", Typeflag: tar.TypeLink, Linkname: anchor.Name},
			prefix: []*tar.Header{anchor},
		},
		{
			name:   "implicit-symlink",
			right:  &tar.Header{Name: backslashDir + "/right.txt", Typeflag: tar.TypeSymlink, Linkname: "target.txt"},
			suffix: []*tar.Header{linkTarget},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, reversed := range []bool{false, true} {
				first, second := slashDir, backslashDir
				children := []*tar.Header{left, tc.right}
				if reversed {
					first, second = second, first
					children[0], children[1] = children[1], children[0]
				}
				entries := slices.Clone(tc.prefix)
				if tc.explicit {
					entries = append(entries,
						&tar.Header{Name: "./" + first + "/", Typeflag: tar.TypeDir, Mode: 0o755},
						&tar.Header{Name: second + "/", Typeflag: tar.TypeDir, Mode: 0o755},
					)
				}
				entries = append(entries, children...)
				entries = append(entries, tc.suffix...)
				body, err := io.ReadAll(tarOf(t, entries...))
				if err != nil {
					t.Fatal(err)
				}
				// A symlink entry runs once where the staging filesystem creates
				// symlinks and once with an injected creation failure, so that the
				// omitted-link outcome is covered on every host.
				modes := []bool{false}
				if tc.right.Typeflag == tar.TypeSymlink {
					modes = []bool{false, true}
				}
				for _, linkUnavailable := range modes {
					for _, existing := range []bool{false, true} {
						name := fmt.Sprintf("reversed=%t/existing=%t", reversed, existing)
						if tc.right.Typeflag == tar.TypeSymlink {
							name = fmt.Sprintf("reversed=%t/existing=%t/link-unavailable=%t", reversed, existing, linkUnavailable)
						}
						t.Run(name, func(t *testing.T) {
							extractor := archiveExtractor{fileLimit: DownloadFileLimit, totalLimit: DownloadTotalLimit, link: (*os.Root).Link}
							if linkUnavailable {
								extractor.symlink = func(*os.Root, string, string) error { return os.ErrPermission }
							} else if tc.right.Typeflag == tar.TypeSymlink && !aliases {
								probe := t.TempDir()
								if err := os.Symlink("probe", filepath.Join(probe, "link")); err != nil {
									t.Skipf("a staged symlink is required: %v", err)
								}
							}
							dest, result, err := downloadCollisionFixtureWith(t, t.TempDir(), existing, body, extractor)
							if aliases {
								checkArchiveCollision(t, dest, result, err, existing, first, second)
								return
							}
							wantFiles, wantWarnings := len(tc.prefix)+len(children)+len(tc.suffix), 0
							if linkUnavailable {
								wantFiles, wantWarnings = wantFiles-1, 1
							}
							if err != nil || result == nil || !result.Directory || result.Files != wantFiles || len(result.Warnings) != wantWarnings {
								t.Fatalf("separator-distinct directory download = %+v, %v", result, err)
							}
							checkDownloadedFiles(t, filepath.Join(dest, filepath.FromSlash(slashDir)), []string{"left.txt"}, []string{"x"})
							rightDir := filepath.Join(dest, backslashDir)
							switch {
							case linkUnavailable:
								wantWarning := backslashDir + "/right.txt: the symbolic link could not be created"
								if result.Warnings[0] != wantWarning {
									t.Fatalf("warnings = %q, want %q", result.Warnings, wantWarning)
								}
								if _, err := os.Lstat(filepath.Join(rightDir, "right.txt")); !errors.Is(err, os.ErrNotExist) {
									t.Fatalf("omitted link exists: %v", err)
								}
								checkDownloadedFiles(t, rightDir, []string{"target.txt"}, []string{"xx"})
							case tc.right.Typeflag == tar.TypeSymlink:
								got, err := os.Readlink(filepath.Join(rightDir, "right.txt"))
								if err != nil || got != tc.right.Linkname {
									t.Fatalf("symlink target = %q, %v, want %q", got, err, tc.right.Linkname)
								}
								checkDownloadedFiles(t, rightDir, []string{"right.txt", "target.txt"}, []string{"xx", "xx"})
							default:
								checkDownloadedFiles(t, rightDir, []string{"right.txt"}, []string{"xx"})
							}
						})
					}
				}
			}
		})
	}
}

func TestDownloadArchiveRepeatedDirectoryName(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"Reports/nested", `Reports\nested`} {
		t.Run(dir, func(t *testing.T) {
			dest, result, err := downloadCaseArchive(t, t.TempDir(), false,
				&tar.Header{Typeflag: tar.TypeReg, Name: "./" + dir + "/left.txt", Mode: 0o644, Size: 1},
				&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o755},
				&tar.Header{Typeflag: tar.TypeDir, Name: "./" + dir, Mode: 0o755},
				&tar.Header{Typeflag: tar.TypeReg, Name: dir + "/right.txt", Mode: 0o644, Size: 2},
			)
			if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 3 {
				t.Fatalf("repeated directory download = %+v, %v", result, err)
			}
			checkDownloadedFiles(t, filepath.Join(dest, filepath.FromSlash(dir)), []string{"left.txt", "right.txt"}, []string{"x", "xx"})
		})
	}
}

func checkDownloadCleanup(t *testing.T, parent string, fake *scriptedDownloadSession) {
	t.Helper()
	if matches := artifactsIn(t, parent, ".sandrun-download-"); len(matches) != 0 {
		t.Fatalf("local staging remains: %v", matches)
	}
	fake.mu.Lock()
	guestArchive := fake.path
	fake.mu.Unlock()
	if guestArchive != "" {
		t.Fatalf("guest archive remains: %s", guestArchive)
	}
}

func checkArchiveLinkWarning(t *testing.T, dest string, result *DownloadResult, err error, link string) {
	t.Helper()
	want := []string{link + ": the symbolic link could not be created"}
	if err != nil || result == nil || !result.Directory || result.Files != 2 || result.Bytes != 3 || !slices.Equal(result.Warnings, want) {
		t.Fatalf("download with unavailable symlink = %+v, %v, want warning %q", result, err, want)
	}
	checkDownloadedFiles(t, dest, []string{"Report.txt", "anchor.txt"}, []string{"xx", "x"})
}

func checkDownloadedFiles(t *testing.T, dir string, names, contents []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if !slices.Equal(got, names) {
		t.Fatalf("destination entries = %v, want %v", got, names)
	}
	for i, name := range names {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != contents[i] {
			t.Errorf("%s = %q, %v, want %q", name, data, err, contents[i])
		}
	}
}

func TestDownloadArchiveUnavailableSymlink(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	extractor := archiveExtractor{
		fileLimit: 100, totalLimit: 1000,
		symlink: func(*os.Root, string, string) error { return os.ErrPermission },
	}
	stats, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "latest", Typeflag: tar.TypeSymlink, Linkname: "logs"},
		&tar.Header{Name: "logs/marker.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
	), dir)
	if err != nil || stats.files != 1 || stats.bytes != 1 ||
		!slices.Equal(stats.warnings, []string{"latest: the symbolic link could not be created"}) {
		t.Fatalf("extraction with unavailable link creation = %+v, %v", stats, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "latest")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed symbolic link creation left an entry: %v", err)
	}
	checkDownloadedFiles(t, filepath.Join(dir, "logs"), []string{"marker.txt"}, []string{"x"})
}

func TestDownloadArchiveRepeatedName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "./file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		&tar.Header{Name: "file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	checkDownloadedFiles(t, dir, []string{"file"}, []string{"xxx"})
}

func TestDownloadArchiveMixedRepeatedName(t *testing.T) {
	t.Parallel()
	const name, target = "report.txt", "anchor.txt"
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, target), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(probe, name)); err != nil {
		t.Skipf("this destination does not support symbolic links: %v", err)
	}
	anchor := &tar.Header{Name: target, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
	file := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}
	link := &tar.Header{Name: "./" + name, Typeflag: tar.TypeSymlink, Linkname: target}

	t.Run("symlink-replaces-regular", func(t *testing.T) {
		dest, _, err := downloadCaseArchive(t, t.TempDir(), false, anchor, file, link)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.Readlink(filepath.Join(dest, name)); err != nil || got != target {
			t.Fatalf("symlink target = %q, %v, want %q", got, err, target)
		}
	})
	t.Run("regular-replaces-symlink", func(t *testing.T) {
		dest, _, err := downloadCaseArchive(t, t.TempDir(), false, anchor, link, file)
		if err != nil {
			t.Fatal(err)
		}
		checkDownloadedFiles(t, dest, []string{target, name}, []string{"x", "xx"})
	})
}

func TestDownloadArchiveRepeatedHardLinkName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "anchor", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		&tar.Header{Name: "file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		&tar.Header{Name: "./file", Typeflag: tar.TypeLink, Linkname: "anchor"},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	checkDownloadedFiles(t, dir, []string{"anchor", "file"}, []string{"xx", "xx"})
}

// A hard-link entry whose source is the staged entry of its own name keeps
// that entry: removing the destination first would remove the source too.
func TestDownloadArchiveSameNameHardLink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, linkName, linkname string }{
		{"dot-name", "./file", "file"},
		{"dot-linkname", "file", "./file"},
		{"both-dot", "./file", "./file"},
		{"plain", "file", "file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const name = "file"
			dir := t.TempDir()
			extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
			stats, err := extractor.extractArchive(t.Context(), tarOf(t,
				&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
				&tar.Header{Name: tc.linkName, Typeflag: tar.TypeLink, Linkname: tc.linkname},
			), dir)
			if err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); err != nil || string(data) != "xxx" {
				t.Fatalf("%s = %q, %v, want %q", name, data, err, "xxx")
			}
			if stats.bytes != 3 {
				t.Fatalf("bytes = %d, want 3", stats.bytes)
			}
		})
	}
}

// A later entry of the same name must still replace the entry that a same-name
// hard link kept, which shows that the name bookkeeping stays consistent.
func TestDownloadArchiveSameNameHardLinkThenReplace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Name: "file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		&tar.Header{Name: "./file", Typeflag: tar.TypeLink, Linkname: "file"},
		&tar.Header{Name: "file", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	checkDownloadedFiles(t, dir, []string{"file"}, []string{"xx"})
}

func TestDownloadArchiveDistinctHardLink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, first, second string }{
		{"case", "Report.txt", "report.txt"},
		{"normalization", "cafe\u0301.txt", "caf\u00e9.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := t.TempDir()
			first := filepath.Join(probe, tc.first)
			second := filepath.Join(probe, tc.second)
			if err := os.WriteFile(first, []byte("probe"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(second); err == nil {
				t.Skip("this destination volume does not store both names separately")
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := os.Link(first, second); err != nil {
				t.Skipf("this destination volume does not support hard links: %v", err)
			}

			// The second regular entry must replace just the distinct hard link,
			// even though it shares the original file's identity before replacement.
			result := t.TempDir()
			extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000, link: (*os.Root).Link}
			stats, err := extractor.extractArchive(t.Context(), tarOf(t,
				&tar.Header{Name: tc.first, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
				&tar.Header{Name: tc.second, Typeflag: tar.TypeLink, Linkname: tc.first},
				&tar.Header{Name: tc.second, Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
			), result)
			if err != nil {
				t.Fatal(err)
			}
			// A real hard link writes no bytes of its own; the copy fallback for a
			// failed link would add the linked file's bytes and make this 7.
			if stats.bytes != 5 {
				t.Fatalf("extracted %d bytes, want 5 (the hard link must not be copied)", stats.bytes)
			}
			checkDownloadedFiles(t, result, []string{tc.first, tc.second}, []string{"xx", "xxx"})
		})
	}
}

// TestReplacePathSerializesAliasedSpellings checks that spellings of one
// entry cannot overlap backup, publication or restore when the volume is not
// provably distinct, that the wait stays cancellable, and that a separate
// parent directory publishes independently.
func TestReplacePathSerializesAliasedSpellings(t *testing.T) { //nolint:paralleltest // Not parallel: replaces probeDistinctNames.
	const first, second = "Report.txt", "report.txt"
	for _, aliased := range []bool{true, false} {
		t.Run(fmt.Sprintf("aliased=%t", aliased), func(t *testing.T) {
			original := probeDistinctNames
			probeDistinctNames = func(string) (bool, *probeCleanupFailure) { return !aliased, nil }
			t.Cleanup(func() { probeDistinctNames = original })

			parent, otherParent := t.TempDir(), t.TempDir()
			dest := filepath.Join(parent, first)
			aliasDest := filepath.Join(parent, second)
			otherDest := filepath.Join(otherParent, second)
			unrelatedDest := filepath.Join(parent, "unrelated.txt")
			stagedFirst := filepath.Join(parent, "staged-first")
			stagedAlias := filepath.Join(parent, "staged-alias")
			stagedOther := filepath.Join(otherParent, "staged-other")
			stagedUnrelated := filepath.Join(parent, "staged-unrelated")
			for path, value := range map[string]string{
				dest: "old", stagedFirst: "first", stagedAlias: "alias", stagedOther: "other", stagedUnrelated: "unrelated",
			} {
				if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			synctest.Test(t, func(t *testing.T) {
				paused := make(chan struct{})
				resume := make(chan struct{})
				firstDone := make(chan error, 1)
				aliasDone := make(chan error, 1)
				otherDone := make(chan error, 1)
				unrelatedDone := make(chan error, 1)
				canceledDone := make(chan error, 1)
				publishErr := errors.New("publication failed")
				go func() {
					_, err := replacePath(t.Context(), stagedFirst, dest, func(from, to string) error {
						if from == stagedFirst {
							close(paused)
							<-resume
							return publishErr
						}
						return os.Rename(from, to)
					})
					firstDone <- err
				}()
				select {
				case <-paused:
				case err := <-firstDone:
					t.Fatalf("publication did not reach the rename barrier: %v", err)
				}
				go func() {
					_, err := replacePath(t.Context(), stagedAlias, aliasDest, os.Rename)
					aliasDone <- err
				}()
				go func() {
					_, err := replacePath(t.Context(), stagedOther, otherDest, os.Rename)
					otherDone <- err
				}()
				go func() {
					_, err := replacePath(t.Context(), stagedUnrelated, unrelatedDest, os.Rename)
					unrelatedDone <- err
				}()
				waitCtx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() {
					_, err := replacePath(waitCtx, stagedAlias, aliasDest, func(_, _ string) error {
						return errors.New("canceled publication tried to rename a file")
					})
					canceledDone <- err
				}()

				synctest.Wait()
				if aliased && len(aliasDone) != 0 {
					t.Error("an aliased spelling published while the first writer held a backup")
				}
				if !aliased && len(aliasDone) == 0 {
					t.Error("a provably distinct name waited for another entry")
				}
				if len(otherDone) == 0 {
					t.Error("a separate parent directory waited for the first writer")
				}
				if len(unrelatedDone) == 0 {
					t.Error("a name that is not an alias waited for the first writer")
				}
				cancel()
				synctest.Wait()
				if aliased {
					if len(canceledDone) == 0 {
						t.Error("a canceled publication kept waiting")
					} else if err := <-canceledDone; !errors.Is(err, context.Canceled) {
						t.Errorf("canceled publication error = %v, want context cancellation", err)
					}
				}
				close(resume)
				if err := <-firstDone; !errors.Is(err, publishErr) {
					t.Errorf("first publication error = %v, want %v", err, publishErr)
				}
				if err := <-otherDone; err != nil {
					t.Errorf("separate parent publication error = %v", err)
				}
				if err := <-unrelatedDone; err != nil {
					t.Errorf("unrelated publication error = %v", err)
				}
				if err := <-aliasDone; err != nil {
					t.Errorf("aliased publication error = %v", err)
				}
				if !aliased {
					<-canceledDone
				}
			})
			if aliased {
				if content, err := os.ReadFile(aliasDest); err != nil || string(content) != "alias" {
					t.Errorf("aliased destination = %q, %v, want alias", content, err)
				}
			}
			if content, err := os.ReadFile(otherDest); err != nil || string(content) != "other" {
				t.Errorf("separate destination = %q, %v, want other", content, err)
			}
			if content, err := os.ReadFile(unrelatedDest); err != nil || string(content) != "unrelated" {
				t.Errorf("unrelated destination = %q, %v, want unrelated", content, err)
			}
		})
	}
}
