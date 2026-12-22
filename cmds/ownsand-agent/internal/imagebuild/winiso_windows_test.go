// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// These tests run the production UTF-8 JSON wrapper of the Windows image
// reads against synthetic localized metadata. They need no Windows image or
// ISO, no elevation and no VM; they start only the Windows PowerShell of the
// host.

// localizedImages are synthetic images with localized edition names.
var localizedImages = []wimImage{
	{1, "Windows 11 Pro"},
	{2, "Windows 11 ホーム"},                   // Japanese
	{3, "Windows 11 프로 한국어"},                // Korean
	{4, "Windows 11 Édition Intégrale éàü"}, // accented Latin
	{5, "Windows 11 专业版 \U0001F5A5"},        // Chinese and a character outside the BMP
}

// psText returns a PowerShell expression that builds s from UTF-16 code
// units, so the script text is independent of how the command line is
// encoded.
func psText(s string) string {
	units := utf16.Encode([]rune(s))
	parts := make([]string, len(units))
	for i, u := range units {
		parts[i] = fmt.Sprintf("0x%04x", u)
	}
	return "(-join ([char[]]@(" + strings.Join(parts, ",") + ")))"
}

// listPipeline returns a pipeline that prints images like listImagesPipeline.
func listPipeline(images []wimImage) string {
	objs := make([]string, len(images))
	for i, im := range images {
		objs[i] = fmt.Sprintf("[pscustomobject]@{ ImageIndex = %d; ImageName = %s }", im.Index, psText(im.Name))
	}
	return "@(" + strings.Join(objs, ", ") + ") | ConvertTo-Json -Compress"
}

// detailsPipeline returns a pipeline that prints one image like
// imageDetailsPipeline.
func detailsPipeline(name string) string {
	return fmt.Sprintf("[pscustomobject]@{ ImageName = %s; InstallationType = 'Client'; Architecture = 9; Version = '10.0.26100'; Languages = @('ja-JP', 'en-US'); DefaultLanguageIndex = 0 } | ConvertTo-Json -Compress", psText(name))
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

// checkLocalizedReads decodes the output of the list and details pipelines
// and selects the localized editions by name and by index.
func checkLocalizedReads(t *testing.T, list, details []byte) {
	t.Helper()
	got, err := parseImageList(list)
	if err != nil {
		t.Fatalf("parse the image list %q: %v", list, err)
	}
	if len(got) != len(localizedImages) {
		t.Fatalf("got %d images, want %d: %+v", len(got), len(localizedImages), got)
	}
	for i, want := range localizedImages {
		if got[i] != want {
			t.Errorf("image %d = %+v, want %+v", i, got[i], want)
		}
		byName, err := selectEdition(got, want.Name)
		if err != nil || byName != want {
			t.Errorf("select %q by name = %+v, %v", want.Name, byName, err)
		}
		byIndex, err := selectEdition(got, fmt.Sprint(want.Index))
		if err != nil || byIndex != want {
			t.Errorf("select index %d = %+v, %v", want.Index, byIndex, err)
		}
	}
	var d wimDetails
	if err := json.Unmarshal(bytes.TrimSpace(details), &d); err != nil {
		t.Fatalf("decode the image details %q: %v", details, err)
	}
	if d.Name != localizedImages[1].Name || d.InstallationType != "Client" || d.Architecture != archAMD64 || d.language() != "ja-JP" {
		t.Errorf("image details = %+v", d)
	}
}

func TestUTF8JSONLocalizedMedia(t *testing.T) {
	ctx := testContext(t)
	list, err := powershellUTF8JSON(ctx, listPipeline(localizedImages))
	if err != nil {
		t.Fatal(err)
	}
	details, err := powershellUTF8JSON(ctx, detailsPipeline(localizedImages[1].Name))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(list, []byte{0xEF, 0xBB, 0xBF}) {
		t.Error("the list output starts with a byte order mark")
	}
	checkLocalizedReads(t, list, details)
}

// TestUTF8JSONASCIIAndSingleImage checks that ASCII names are unchanged and
// that a single image, which ConvertTo-Json writes as an object, still parses.
func TestUTF8JSONASCIIAndSingleImage(t *testing.T) {
	ctx := testContext(t)
	one := []wimImage{{1, "Windows Server 2025 Standard Evaluation"}}
	out, err := powershellUTF8JSON(ctx, listPipeline(one))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(out), []byte("{")) {
		t.Fatalf("a single image is not an object: %s", out)
	}
	got, err := parseImageList(out)
	if err != nil || len(got) != 1 || got[0] != one[0] {
		t.Fatalf("single image = %+v, %v", got, err)
	}
	if im, err := selectEdition(got, "windows server 2025 standard evaluation"); err != nil || im != one[0] {
		t.Errorf("case-insensitive select = %+v, %v", im, err)
	}
	ascii := []wimImage{{1, "Windows 11 Pro"}, {2, "Windows 11 Home"}}
	out, err = powershellUTF8JSON(ctx, listPipeline(ascii))
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"ImageIndex":1,"ImageName":"Windows 11 Pro"},{"ImageIndex":2,"ImageName":"Windows 11 Home"}]`; string(bytes.TrimSpace(out)) != want {
		t.Errorf("ASCII output = %q, want %q", out, want)
	}
}

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procSetConsoleOutputCP    = kernel32.NewProc("SetConsoleOutputCP")
)

// oemCodePageHelper marks the copy of the test process that runs the code
// page matrix in its own console.
const oemCodePageHelper = "OWNSAND_TEST_OEM_CODE_PAGE_HELPER"

// consoleProcessCount returns the number of processes that are attached to
// the console of the test process, or 0 when it has no console.
func consoleProcessCount() uint32 {
	var pids [1]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return uint32(n)
}

// setConsoleOutputCP sets the output code page of the console of the test
// process, which the child PowerShell processes share.
func setConsoleOutputCP(cp uint32) error {
	if r, _, err := procSetConsoleOutputCP.Call(uintptr(cp)); r == 0 {
		return err
	}
	return nil
}

// TestUTF8JSONUnderOEMCodePages simulates localized hosts: it sets a console
// output code page, which Windows PowerShell uses to encode redirected
// standard output, to an OEM or ANSI code page of a localized Windows and
// reads the synthetic localized metadata through the wrapper. The output code
// page belongs to the console, which the caller shell and other test runs can
// share, so the matrix runs in a copy of the test process that has its own
// console. It skips a code page that is not installed.
func TestUTF8JSONUnderOEMCodePages(t *testing.T) {
	if os.Getenv(oemCodePageHelper) != "" {
		runOEMCodePageMatrix(t)
		return
	}
	// Longer than the deadline of the matrix, so that the helper can report
	// its own failure.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), oemCodePageHelper+"=1")
	// CREATE_NO_WINDOW gives the helper a new console without a window.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	// A PowerShell process that outlives a killed helper keeps the output
	// pipe open.
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	t.Logf("code page matrix in its own console:\n%s", out)
	if err != nil {
		t.Fatalf("run the code page matrix: %v", err)
	}
	// A run that matches no test also exits successfully.
	if !bytes.Contains(out, []byte("--- PASS: "+t.Name())) {
		t.Fatal("the helper process did not run the code page matrix")
	}
}

func runOEMCodePageMatrix(t *testing.T) {
	// Never change the code page of a console that another process uses.
	if n := consoleProcessCount(); n != 1 {
		t.Fatalf("%d processes are attached to the console, want only the helper", n)
	}
	ctx := testContext(t)
	for _, cp := range []uint32{437, 850, 932, 936, 949, 1252} {
		t.Run(fmt.Sprintf("cp%d", cp), func(t *testing.T) {
			if err := setConsoleOutputCP(cp); err != nil {
				t.Skipf("code page %d is not available: %v", cp, err)
			}
			list, err := powershellUTF8JSON(ctx, listPipeline(localizedImages))
			if err != nil {
				t.Fatal(err)
			}
			details, err := powershellUTF8JSON(ctx, detailsPipeline(localizedImages[1].Name))
			if err != nil {
				t.Fatal(err)
			}
			checkLocalizedReads(t, list, details)

			// Control: the unwrapped script is the behavior before the fix. It
			// must lose the names, which shows that this code page changes
			// the PowerShell output; where it does not, the check above does
			// not reproduce the problem.
			legacy, err := powershell(ctx, listPipeline(localizedImages))
			if err != nil {
				t.Fatal(err)
			}
			if legacyListUnchanged(legacy, localizedImages) {
				t.Logf("code page %d did not change the unwrapped PowerShell output; this run does not reproduce the problem", cp)
			}
		})
	}
}

// legacyListUnchanged reports whether the unwrapped PowerShell output decodes
// to exactly the expected image list, so the code page did not change any
// name. It compares every row, because a code page can damage the names of
// only some of the editions.
func legacyListUnchanged(legacy []byte, want []wimImage) bool {
	got, err := parseImageList(legacy)
	return err == nil && slices.Equal(got, want)
}

// TestLegacyListUnchanged checks the decision of the legacy control: only a
// list that equals the complete expected list is reported as unchanged.
func TestLegacyListUnchanged(t *testing.T) {
	// wimImage carries the JSON names that the PowerShell pipeline writes.
	psList := func(images []wimImage) []byte {
		out, err := json.Marshal(images)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	changed := func(mutate func([]wimImage)) []wimImage {
		images := slices.Clone(localizedImages)
		mutate(images)
		return images
	}
	tests := []struct {
		name   string
		output []byte
		want   bool
	}{
		{"all rows unchanged", psList(localizedImages), true},
		{"only the Korean name changed", psList(changed(func(im []wimImage) { im[2].Name = "Windows 11 ?? ???" })), false},
		{"only the Chinese name changed", psList(changed(func(im []wimImage) { im[4].Name = "Windows 11 ??? ??" })), false},
		{"only the Latin name changed", psList(changed(func(im []wimImage) { im[3].Name = "Windows 11 ?dition Int?grale" })), false},
		{"only the first row changed", psList(changed(func(im []wimImage) { im[0].Name = "Windows 11 Home" })), false},
		{"the Japanese row stays and another index changed", psList(changed(func(im []wimImage) { im[3].Index = 9 })), false},
		{"a row was dropped", psList(localizedImages[:4]), false},
		{"a row was added", psList(append(slices.Clone(localizedImages), wimImage{6, "Windows 11 Education"})), false},
		{"not JSON", []byte("not json"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := legacyListUnchanged(tt.output, localizedImages); got != tt.want {
				t.Errorf("legacyListUnchanged = %v, want %v for %s", got, tt.want, tt.output)
			}
		})
	}
}

// TestUTF8JSONWithoutWindow runs the wrapper in a PowerShell process that
// has no console window (CREATE_NO_WINDOW). It does not test a process with no console at all: Windows
// PowerShell 5.1 started with DETACHED_PROCESS does not run its script.
func TestUTF8JSONWithoutWindow(t *testing.T) {
	ctx := testContext(t)
	cmd := powershellCommand(ctx, utf8JSONScript(listPipeline(localizedImages)))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run without a window: %v: %s", err, stderr.String())
	}
	got, err := parseImageList(stdout.Bytes())
	if err != nil || len(got) != len(localizedImages) {
		t.Fatalf("image list without a window = %+v, %v (stderr %q)", got, err, stderr.String())
	}
	for i := range localizedImages {
		if got[i] != localizedImages[i] {
			t.Errorf("image %d = %+v, want %+v", i, got[i], localizedImages[i])
		}
	}
}

// The production mount script marks an error that Mount-DiskImage reports, and
// a command that was killed does not carry the mark. The missing file needs no
// elevation and attaches nothing.
func TestISOMountScriptMarksAReportedFailureWindows(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.iso")
	_, err := powershell(testContext(t), isoMountScript, "OWNSAND_ISO="+missing)
	if err == nil || !reportedMountFailure(err) {
		t.Fatalf("mount of a missing file = %v, want a reported mount failure", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = powershell(ctx, "Start-Sleep 60")
	if err == nil || reportedMountFailure(err) {
		t.Fatalf("killed command = %v, want an unreported failure", err)
	}
}
