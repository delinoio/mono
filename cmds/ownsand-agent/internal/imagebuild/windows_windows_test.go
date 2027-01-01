// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSelectEdition(t *testing.T) {
	t.Parallel()
	list := []wimImage{
		{4, "Windows Server 2025 Datacenter Evaluation (Desktop Experience)"},
		{1, "Windows Server 2025 Standard Evaluation"},
		{2, "Windows Server 2025 Standard Evaluation (Desktop Experience)"},
	}
	for _, tc := range []struct {
		name    string
		edition string
		want    int
		ok      bool
	}{
		{"default index", "", 1, true},
		{"numeric index", "2", 2, true},
		{"trimmed numeric index", " 4 ", 4, true},
		{"missing index", "3", 0, false},
		{"exact name", "Windows Server 2025 Datacenter Evaluation (Desktop Experience)", 4, true},
		{"unique folded name", "windows server 2025 standard evaluation", 1, true},
		{"missing name", "Windows 11 Pro", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectEdition(list, tc.edition)
			if (err == nil) != tc.ok || (tc.ok && got.Index != tc.want) {
				t.Errorf("selectEdition(%q) = %+v, %v", tc.edition, got, err)
			}
			if err != nil && !strings.Contains(err.Error(), "4: Windows Server 2025 Datacenter") {
				t.Errorf("error %q does not list the editions", err)
			}
		})
	}

	caseVariants := []wimImage{
		{4, "WINDOWS 11 PRO"},
		{1, "Windows 11 Pro"},
	}
	t.Run("exact mixed-case name", func(t *testing.T) {
		got, err := selectEdition(caseVariants, "Windows 11 Pro")
		if err != nil || got.Index != 1 {
			t.Errorf("selectEdition(%q) = %+v, %v; want index 1", "Windows 11 Pro", got, err)
		}
	})
	t.Run("exact uppercase name", func(t *testing.T) {
		got, err := selectEdition(caseVariants, "WINDOWS 11 PRO")
		if err != nil || got.Index != 4 {
			t.Errorf("selectEdition(%q) = %+v, %v; want index 4", "WINDOWS 11 PRO", got, err)
		}
	})
	t.Run("ambiguous folded name", func(t *testing.T) {
		got, err := selectEdition(caseVariants, "windows 11 pro")
		if err == nil {
			t.Fatalf("selectEdition(%q) = %+v, nil; want an error", "windows 11 pro", got)
		}
		for _, want := range []string{"multiple images", "1: Windows 11 Pro", "4: WINDOWS 11 PRO", "--edition", "index or an exact name"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "has no image") {
			t.Errorf("error %q reports a missing image", err)
		}
	})
	t.Run("missing name keeps missing-image error", func(t *testing.T) {
		_, err := selectEdition(caseVariants, "Windows 10 Home")
		if err == nil || !strings.Contains(err.Error(), "has no image named") || strings.Contains(err.Error(), "multiple images") {
			t.Errorf("selectEdition(missing) error = %v; want the missing-image error", err)
		}
	})
}

func TestParseImageList(t *testing.T) {
	t.Parallel()
	one, err := parseImageList([]byte(`{"ImageIndex":1,"ImageName":"Windows 11 Pro"}` + "\r\n"))
	if err != nil || len(one) != 1 || one[0].Name != "Windows 11 Pro" {
		t.Fatalf("single image %+v %v", one, err)
	}
	two, err := parseImageList([]byte(`[{"ImageIndex":1,"ImageName":"A"},{"ImageIndex":2,"ImageName":"B"}]`))
	if err != nil || len(two) != 2 || two[1].Index != 2 {
		t.Fatalf("two images %+v %v", two, err)
	}
	if _, err := parseImageList([]byte(`[]`)); err == nil {
		t.Fatal("empty list accepted")
	}
}

func TestGuestMinimums(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, installationType, version string
		wantCPUs                        int32
		wantMemoryMiB                   int64
	}{
		{"client", "Client", "10.0.26100", 2, 4096},
		{"server with desktop experience 2022", "Server", "10.0.20348", 1, 2048},
		{"server with desktop experience 2025", "Server", "10.0.26100", 1, 2048},
		{"server core 2022", "Server Core", "10.0.20348", 1, 1024},
		{"server core 2022 with revision", "Server Core", "10.0.20348.587", 1, 1024},
		{"server core just below the 2025 build", "Server Core", "10.0.26099", 1, 1024},
		{"server core 2025", "Server Core", "10.0.26100", 1, 2048},
		{"server core 2025 with revision", "Server Core", "10.0.26100.1742", 1, 2048},
		{"server core after 2025", "Server Core", "10.0.26200", 1, 2048},
		{"server core lowercase", "server core", "10.0.26100", 1, 2048},
		{"server core without a version", "Server Core", "", 1, 1024},
		{"server core with an unparseable version", "Server Core", "10.0.abc", 1, 1024},
		{"server core with a short version", "Server Core", "10.0", 1, 1024},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cpus, mem := guestMinimums(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), tt.installationType, tt.version)
			if cpus != tt.wantCPUs || mem != tt.wantMemoryMiB {
				t.Errorf("guestMinimums(%q, %q) = %d vCPUs %d MiB; want %d vCPUs %d MiB", tt.installationType, tt.version, cpus, mem, tt.wantCPUs, tt.wantMemoryMiB)
			}
		})
	}
}

func TestGuestMinimumsLogsAnUnparseableServerCoreVersion(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	_, mem := guestMinimums(slog.New(slog.NewTextHandler(&logs, nil)), "Server Core", "unknown")
	if mem != 1024 || !strings.Contains(logs.String(), "unknown") {
		t.Errorf("memory %d MiB, logs %q; want 1024 MiB and a log of the version", mem, logs.String())
	}
	logs.Reset()
	guestMinimums(slog.New(slog.NewTextHandler(&logs, nil)), "Server Core", "10.0.26100")
	if logs.Len() != 0 {
		t.Errorf("a parseable version logged %q", logs.String())
	}
}

// TestResolveBuildResourcesAtTheServerCoreMinimum checks the validation
// boundaries and the memory that the build writes to the image metadata (the
// minimum, not the build VM memory) for Server Core 2025 and 2022.
func TestResolveBuildResourcesAtTheServerCoreMinimum(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	tests := []struct {
		name, version string
		memoryMiB     int64
		wantMemory    int64
		wantMinimum   int64
		wantErr       bool
	}{
		{"2025 default memory", "10.0.26100", 0, 4096, 2048, false},
		{"2025 just below the minimum", "10.0.26100", 2047, 0, 2048, true},
		{"2025 at the minimum", "10.0.26100", 2048, 2048, 2048, false},
		{"2025 with the 2022 minimum", "10.0.26100", 1024, 0, 2048, true},
		{"2022 default memory", "10.0.20348", 0, 4096, 1024, false},
		{"2022 just below the minimum", "10.0.20348", 1023, 0, 1024, true},
		{"2022 at the minimum", "10.0.20348", 1024, 1024, 1024, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			minCPUs, minMemory := guestMinimums(logger, "Server Core", tt.version)
			if minMemory != tt.wantMinimum {
				t.Fatalf("metadata minimum memory = %d MiB; want %d MiB", minMemory, tt.wantMinimum)
			}
			cpus, memory, err := resolveBuildResources(Options{MemoryMiB: tt.memoryMiB}, "Windows Server Core", minCPUs, minMemory, 8)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), strconv.FormatInt(tt.wantMinimum, 10)+" MiB") {
					t.Fatalf("error = %v; want one that names %d MiB", err, tt.wantMinimum)
				}
				return
			}
			if err != nil || memory != tt.wantMemory || cpus != 2 {
				t.Fatalf("resolveBuildResources = %d vCPUs %d MiB, %v; want 2 vCPUs %d MiB", cpus, memory, err, tt.wantMemory)
			}
		})
	}
}

func TestRandomPassword(t *testing.T) {
	t.Parallel()
	// The documented length, written here so that a change of passwordLength
	// fails this test.
	const wantLength = 24
	seen := map[string]bool{}
	for range 50 {
		p, err := randomPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != wantLength || seen[p] {
			t.Fatalf("password length %d or repeated", len(p))
		}
		seen[p] = true
		var lower, upper, digit, symbol bool
		for _, c := range p {
			switch {
			case unicode.IsLower(c):
				lower = true
			case unicode.IsUpper(c):
				upper = true
			case unicode.IsDigit(c):
				digit = true
			default:
				symbol = true
			}
		}
		if !lower || !upper || !digit || !symbol || strings.ContainsAny(p, `<>&"'`) {
			t.Fatal("password misses a character class or has an XML-special character")
		}
	}
}

func TestUnattendXML(t *testing.T) {
	t.Parallel()
	const password = "Ab3#secret-test-value"
	b, err := unattendXML(unattendSettings{Language: "en-US", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Settings []struct {
			Pass       string `xml:"pass,attr"`
			Components []struct {
				Name         string `xml:"name,attr"`
				Arch         string `xml:"processorArchitecture,attr"`
				ComputerName string `xml:"ComputerName"`
				UILanguage   string `xml:"UILanguage"`
				OOBE         struct {
					HideEULAPage             bool `xml:"HideEULAPage"`
					HideOnlineAccountScreens bool `xml:"HideOnlineAccountScreens"`
					ProtectYourPC            int  `xml:"ProtectYourPC"`
				} `xml:"OOBE"`
				AdminPassword string `xml:"UserAccounts>AdministratorPassword>Value"`
				LocalAccount  string `xml:"UserAccounts>LocalAccounts>LocalAccount>Name"`
				LocalPassword string `xml:"UserAccounts>LocalAccounts>LocalAccount>Password>Value"`
			} `xml:"component"`
		} `xml:"settings"`
	}
	if err := xml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	type componentKey struct {
		pass string
		name string
	}
	passes := map[string]bool{}
	components := map[componentKey]bool{}
	for _, s := range doc.Settings {
		passes[s.Pass] = true
		for _, c := range s.Components {
			components[componentKey{pass: s.Pass, name: c.Name}] = true
			if c.Arch != "amd64" {
				t.Errorf("component %s architecture %q", c.Name, c.Arch)
			}
			switch {
			case s.Pass == "specialize" && c.ComputerName != "sandbox":
				t.Errorf("computer name %q", c.ComputerName)
			case s.Pass == "oobeSystem" && c.Name == "Microsoft-Windows-Shell-Setup":
				if !c.OOBE.HideEULAPage || !c.OOBE.HideOnlineAccountScreens || c.OOBE.ProtectYourPC != 3 {
					t.Errorf("OOBE settings %+v", c.OOBE)
				}
				if c.AdminPassword != password || c.LocalPassword != password || c.LocalAccount != guestLocalAccount {
					t.Error("accounts are not set")
				}
			case s.Pass == "oobeSystem" && c.Name == "Microsoft-Windows-International-Core" && c.UILanguage != "en-US":
				t.Errorf("UI language %q", c.UILanguage)
			}
		}
	}
	if !passes["specialize"] || !passes["oobeSystem"] || len(passes) != 2 {
		t.Errorf("passes %v", passes)
	}
	for _, required := range []componentKey{
		{pass: "specialize", name: "Microsoft-Windows-Shell-Setup"},
		{pass: "oobeSystem", name: "Microsoft-Windows-Shell-Setup"},
		{pass: "oobeSystem", name: "Microsoft-Windows-International-Core"},
	} {
		if !components[required] {
			t.Errorf("pass %q is missing required component %q", required.pass, required.name)
		}
	}
	if _, err := unattendXML(unattendSettings{Language: "en-US<x>", Password: password}); err == nil {
		t.Error("invalid language accepted")
	}
	if _, err := unattendXML(unattendSettings{Language: "en-US", Password: "a<b"}); err == nil {
		t.Error("XML-special password accepted")
	}
}

// TestBuildLogsHoldNoPassword runs the production answer-file install step
// against a temporary directory with a synthetic password and checks that
// its log events, the generated SetupComplete.cmd and every other log line
// never carry the password. It needs no Windows image, elevation or VM.
func TestBuildLogsHoldNoPassword(t *testing.T) {
	t.Parallel()
	const password = "Synthetic-Pw-9f3a1c7e!"
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	root := t.TempDir()
	guest := bytes.Repeat([]byte{0xAB}, 1234)
	guestPath := filepath.Join(t.TempDir(), "ownsand-guest.exe")
	if err := os.WriteFile(guestPath, guest, 0o600); err != nil {
		t.Fatal(err)
	}
	newPassword := func() (string, error) { return password, nil }
	if err := installSetupFiles(logger, root, guestPath, "en-US", newPassword); err != nil {
		t.Fatal(err)
	}
	logs := buf.String()
	if !strings.Contains(logs, "answer file, SetupComplete.cmd and guest helper installed") ||
		!strings.Contains(logs, "guest_binary_bytes=1234") {
		t.Errorf("install event missing or wrong guest size: %s", logs)
	}
	if strings.Contains(logs, password) {
		t.Errorf("log holds the password: %s", logs)
	}
	script, err := os.ReadFile(filepath.Join(root, "Windows", "Setup", "Scripts", "SetupComplete.cmd"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), password) {
		t.Error("SetupComplete.cmd holds the password")
	}
	if string(script) != setupCompleteCmd() {
		t.Errorf("SetupComplete.cmd differs from setupCompleteCmd:\n%s", script)
	}
	answerPath := filepath.Join(root, "Windows", "Panther", "unattend.xml")
	wantAnswer, err := unattendXML(unattendSettings{Language: "en-US", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := os.ReadFile(answerPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(answer, wantAnswer) {
		t.Error("unattend.xml differs from the generated answer")
	}
	installed, err := os.ReadFile(filepath.Join(root, hcsrt.WindowsGuestBinary[len(`C:\`):]))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(installed, guest) {
		t.Error("guest helper copy differs from the source")
	}
	// The documented destination, written here so that a change of the
	// installer path fails this test.
	license, err := os.ReadFile(filepath.Join(root, `Program Files\OwnSand\ownsand-guest-LICENSE.txt`))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(license, source) {
		t.Errorf("the installed guest helper license differs from %s", guestLicenseSource)
	}

	// Existing regular files, including any older trailing bytes, are replaced.
	if err := os.WriteFile(answerPath, bytes.Repeat([]byte{'x'}, len(wantAnswer)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installSetupFiles(logger, root, guestPath, "en-US", newPassword); err != nil {
		t.Fatal(err)
	}
	if answer, err := os.ReadFile(answerPath); err != nil || !bytes.Equal(answer, wantAnswer) {
		t.Errorf("unattend.xml was not replaced with the generated answer: %v", err)
	}
}

func TestInstallSetupFilesRejectsJunction(t *testing.T) {
	t.Parallel()
	const password = "Synthetic-Pw-9f3a1c7e!"
	const answerPath = `Windows\Panther\unattend.xml`
	guestPath := filepath.Join(t.TempDir(), "ownsand-guest.exe")
	if err := os.WriteFile(guestPath, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	guestDestination := hcsrt.WindowsGuestBinary[len(`C:\`):]
	for _, tc := range []struct {
		junction    string
		destination string
	}{
		{`Windows`, answerPath},
		{`Windows\Panther`, answerPath},
		{`Windows\Setup\Scripts`, `Windows\Setup\Scripts\SetupComplete.cmd`},
		{filepath.Dir(guestDestination), guestDestination},
		{answerPath, answerPath},
	} {
		t.Run(tc.junction, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "image")
			target := filepath.Join(base, "target")
			relativeJunction := filepath.Join("image", tc.junction)
			junction := filepath.Join(base, relativeJunction)
			if err := os.MkdirAll(filepath.Dir(junction), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			// A junction on a local NTFS volume needs no symlink privilege.
			cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", relativeJunction, "target")
			cmd.Dir = base
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("create test junction: %v: %s", err, out)
			}
			t.Cleanup(func() {
				if err := os.Remove(junction); err != nil {
					t.Error(err)
				}
			})
			targetInfo, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			junctionInfo, err := os.Stat(junction)
			if err != nil || !os.SameFile(targetInfo, junctionInfo) {
				t.Fatalf("junction does not resolve to its test target: %v", err)
			}

			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			err = installSetupFiles(logger, root, guestPath, "en-US", func() (string, error) { return password, nil })
			if err == nil || !strings.Contains(err.Error(), strconv.Quote(tc.junction)) || !strings.Contains(err.Error(), "reparse point") {
				t.Fatalf("install error = %v, want a reparse point error for %q", err, tc.junction)
			}
			var entry struct {
				RelativePath string `json:"relative_path"`
				Reason       string `json:"reason"`
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.RelativePath != tc.destination || entry.Reason != err.Error() {
				t.Error("the log lacks the relative setup path or rejection reason")
			}
			if strings.Contains(logs.String(), password) || strings.Contains(err.Error(), password) {
				t.Error("a diagnostic includes the password")
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Errorf("junction target is no longer empty: %v, %v", entries, err)
			}
		})
	}
}

func TestSetupCompleteCmd(t *testing.T) {
	t.Parallel()
	s := setupCompleteCmd()
	for _, want := range []string{
		`sc.exe create ownsand-guest binPath= "\"C:\Program Files\OwnSand\ownsand-guest.exe\" --listen hvsock://00000400-facb-11e6-bd58-64006a7986d3 --grow-disk" start= auto obj= LocalSystem`,
		"sc.exe failure ownsand-guest reset= 86400 actions= restart/",
		"sc.exe failureflag ownsand-guest 1",
		"sc.exe start ownsand-guest",
		`del /f /q "%WINDIR%\Panther\unattend.xml"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("SetupComplete.cmd lacks %q:\n%s", want, s)
		}
	}
	if !strings.Contains(s, "\r\n") {
		t.Error("SetupComplete.cmd needs CRLF line ends")
	}
	// The build waits for the script to disappear, so it must remove itself last.
	if !strings.HasSuffix(s, "\r\n"+`del /f /q "%~f0"`+"\r\n") {
		t.Errorf("SetupComplete.cmd does not end with its self-removal:\n%s", s)
	}
}

func TestDiskpartScript(t *testing.T) {
	t.Parallel()
	want := []string{
		"select disk 3",
		"clean",
		"convert gpt",
		"create partition efi size=260",
		`format quick fs=fat32 label="System"`,
		"assign letter=S",
		"create partition msr size=16",
		"create partition primary",
		`format quick fs=ntfs label="Windows"`,
		"assign letter=W",
		"exit",
		"",
	}
	if got := strings.Split(diskpartScript(3, "S", "W"), "\r\n"); !slices.Equal(got, want) {
		t.Fatalf("diskpartScript commands:\ngot  %q\nwant %q", got, want)
	}
}

// waitForChild is a guest runner that blocks until its context ends and
// returns an RPC-style error that wraps the context error.
func waitForChild(ctx context.Context, _ string, _ guestclient.Dialer, _ []string) (int64, error) {
	<-ctx.Done()
	return 0, fmt.Errorf("receive: %w", ctx.Err())
}

func TestRunGuestCodeDeadlines(t *testing.T) {
	t.Parallel()
	command := []string{`C:\Windows\System32\reg.exe`}
	t.Run("parent deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err := runGuestCodeWith(ctx, waitForChild, nil, command)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error %v lost context.DeadlineExceeded", err)
			}
			if !strings.Contains(err.Error(), "build deadline expired while waiting for the guest result") || strings.Contains(err.Error(), "no result within") {
				t.Errorf("error %q has the wrong diagnostic", err)
			}
			if !strings.Contains(err.Error(), "receive:") {
				t.Errorf("error %q lost the RPC error", err)
			}
		})
	})
	t.Run("command timer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, err := runGuestCodeWith(context.Background(), waitForChild, nil, command)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error %v lost context.DeadlineExceeded", err)
			}
			if !strings.HasPrefix(err.Error(), "no result within 5m0s") || !strings.Contains(err.Error(), "receive:") {
				t.Errorf("error %q has the wrong diagnostic", err)
			}
		})
	})
	t.Run("dial deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			run := func(context.Context, string, guestclient.Dialer, []string) (int64, error) {
				return 0, &guestclient.DialError{Err: context.DeadlineExceeded}
			}
			_, err := runGuestCodeWith(context.Background(), run, nil, command)
			var dialErr *guestclient.DialError
			if !errors.As(err, &dialErr) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error %v lost the dial error or sentinel", err)
			}
			if !strings.Contains(err.Error(), "dial guest helper") || strings.Contains(err.Error(), "no result within") {
				t.Errorf("error %q has the wrong diagnostic", err)
			}
		})
	})
	t.Run("parent cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := runGuestCodeWith(ctx, waitForChild, nil, command)
			if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error %v changed the cancel handling", err)
			}
		})
	})
	t.Run("other results", func(t *testing.T) {
		rpcErr := errors.New("stream reset")
		for _, tc := range []struct {
			name string
			code int64
			err  error
		}{{"exit code", 7, nil}, {"rpc error", 0, rpcErr}, {"success", 0, nil}} {
			run := func(context.Context, string, guestclient.Dialer, []string) (int64, error) { return tc.code, tc.err }
			code, err := runGuestCodeWith(context.Background(), run, func(context.Context) (net.Conn, error) { return nil, nil }, command)
			if code != tc.code || err != tc.err {
				t.Errorf("%s: got %d, %v", tc.name, code, err)
			}
		}
	})
}

// cancelOnMessageHandler is a slog handler that calls cancel when a record
// whose message starts with message is handled.
type cancelOnMessageHandler struct {
	message string
	cancel  context.CancelFunc
}

func (h cancelOnMessageHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h cancelOnMessageHandler) Handle(_ context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, h.message) {
		h.cancel()
	}
	return nil
}

func (h cancelOnMessageHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h cancelOnMessageHandler) WithGroup(string) slog.Handler { return h }

// A build canceled after the image was applied and the ISO released must
// return before it creates the first-boot VM; a live build starts it.
func TestStartFirstBootVM(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	// The options carry their own logger, so a helper that replaces it with
	// the build logger is detected.
	opts := hcsrt.BuildVMOptions{
		ID:        "ownsand-image-build-windows-test",
		Disk:      `C:\synthetic\build\disk.vhdx`,
		Dir:       `C:\synthetic\console`,
		VCPUs:     2,
		MemoryMiB: 4096,
		Logger:    slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
	t.Run("canceled context skips the start", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		started := 0
		vm, err := startFirstBootVM(ctx, logger, opts, func(hcsrt.BuildVMOptions) (*hcsrt.BuildVM, error) {
			started++
			return &hcsrt.BuildVM{}, nil
		})
		if !errors.Is(err, context.Canceled) || vm != nil {
			t.Fatalf("startFirstBootVM = %v, %v; want nil and context.Canceled", vm, err)
		}
		if started != 0 {
			t.Errorf("the first-boot VM started %d times after cancellation", started)
		}
	})
	t.Run("cancellation during the boot log skips the start", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// The handler cancels the build while the boot message is logged.
		cancelingLogger := slog.New(cancelOnMessageHandler{message: "booting the image once", cancel: cancel})
		started := 0
		vm, err := startFirstBootVM(ctx, cancelingLogger, opts, func(hcsrt.BuildVMOptions) (*hcsrt.BuildVM, error) {
			started++
			return &hcsrt.BuildVM{}, nil
		})
		if !errors.Is(err, context.Canceled) || vm != nil {
			t.Fatalf("startFirstBootVM = %v, %v; want nil and context.Canceled", vm, err)
		}
		if started != 0 {
			t.Errorf("the first-boot VM started %d times after cancellation during the boot log", started)
		}
	})
	t.Run("live context starts the VM", func(t *testing.T) {
		t.Parallel()
		want := &hcsrt.BuildVM{}
		var got hcsrt.BuildVMOptions
		vm, err := startFirstBootVM(context.Background(), logger, opts, func(o hcsrt.BuildVMOptions) (*hcsrt.BuildVM, error) {
			got = o
			return want, nil
		})
		if err != nil || vm != want {
			t.Fatalf("startFirstBootVM = %p, %v; want the started VM", vm, err)
		}
		if got != opts {
			t.Errorf("start options = %+v, want %+v", got, opts)
		}
	})
	t.Run("start failure is returned", func(t *testing.T) {
		t.Parallel()
		startErr := errors.New("create the compute system")
		vm, err := startFirstBootVM(context.Background(), logger, opts, func(hcsrt.BuildVMOptions) (*hcsrt.BuildVM, error) {
			return nil, startErr
		})
		if !errors.Is(err, startErr) || vm != nil {
			t.Fatalf("startFirstBootVM = %v, %v; want nil and the start error", vm, err)
		}
	})
}

// An incompatible host fails the builder selection and Build before the
// destination lock, staging or the images directory is touched.
func TestWindowsBuilderRejectsIncompatibleHosts(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: it replaces the package-level probe.
	for _, tc := range []struct {
		name        string
		machine     uint16
		probeErr    error
		unsupported bool
		ok          bool
	}{
		{name: "native Arm64", machine: 0xAA64, unsupported: true},
		{name: "native amd64", machine: 0x8664, ok: true},
		{name: "probe failure", probeErr: errors.New("probe broke")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer SetWindowsNativeMachineForTest(func() (uint16, error) { return tc.machine, tc.probeErr })()
			builder, err := windowsBuilder()
			if tc.ok {
				if err != nil || builder == nil {
					t.Fatalf("windowsBuilder = %v, %v; want the builder", builder != nil, err)
				}
				return
			}
			if builder != nil || err == nil || errors.Is(err, ErrUnsupported) != tc.unsupported {
				t.Fatalf("windowsBuilder = %v, %v; want an error with ErrUnsupported=%t", builder != nil, err, tc.unsupported)
			}

			// Build stops in Prepare, so a held destination lock and its
			// staging sentinel stay untouched and the error is not ErrBuildInProgress.
			imagesDir := t.TempDir()
			dir := imageDir(t, imagesDir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
			holder := startLockHolder(t, dir)
			defer func() {
				_ = holder.stdin.Close()
				_ = holder.wait(t)
			}()
			iso := filepath.Join(t.TempDir(), "placeholder.iso")
			if err := os.WriteFile(iso, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			buildErr := Build(t.Context(), Options{
				ImagesDir:   imagesDir,
				GuestOS:     ownsandv1.GuestOs_GUEST_OS_WINDOWS,
				ISO:         iso,
				GuestBinary: fakeGuestBinary(t, ownsandv1.GuestOs_GUEST_OS_WINDOWS),
				Logger:      lockTestLogger(),
			})
			if errors.Is(buildErr, ErrBuildInProgress) || errors.Is(buildErr, ErrUnsupported) != tc.unsupported || buildErr == nil {
				t.Fatalf("Build = %v, want the host error with ErrUnsupported=%t", buildErr, tc.unsupported)
			}
			if got, err := os.ReadFile(filepath.Join(images.BuildDir(dir), stagingSentinel)); err != nil || string(got) != "staged" {
				t.Fatalf("the staging sentinel changed: %q, %v", got, err)
			}
		})
	}
}

// An already canceled Windows build returns the context error before it resets
// staging, so the diagnostics of an earlier failed build stay; a live context
// replaces staging with an empty directory.
func TestResetWindowsBuildDir(t *testing.T) {
	t.Parallel()
	const stagedDiagnostics = "earlier failed build"
	stage := func(t *testing.T) (dir, diagnostic string) {
		t.Helper()
		dir = filepath.Join(t.TempDir(), "windows.build")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		diagnostic = filepath.Join(dir, "console.log")
		if err := os.WriteFile(diagnostic, []byte(stagedDiagnostics), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir, diagnostic
	}

	t.Run("canceled context keeps staged diagnostics", func(t *testing.T) {
		t.Parallel()
		dir, diagnostic := stage(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := resetWindowsBuildDir(ctx, dir); !errors.Is(err, context.Canceled) {
			t.Fatalf("resetWindowsBuildDir = %v, want context.Canceled", err)
		}
		if got, err := os.ReadFile(diagnostic); err != nil || string(got) != stagedDiagnostics {
			t.Fatalf("staged diagnostics = %q, %v; want %q", got, err, stagedDiagnostics)
		}
	})

	t.Run("live context resets staging", func(t *testing.T) {
		t.Parallel()
		dir, diagnostic := stage(t)
		if err := resetWindowsBuildDir(context.Background(), dir); err != nil {
			t.Fatalf("resetWindowsBuildDir = %v, want nil", err)
		}
		if _, err := os.Lstat(diagnostic); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("earlier diagnostics survived the reset: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("staging after the reset = %v, %v; want an empty directory", entries, err)
		}
	})
}

type fakeWindowsBuildVM struct {
	helperVersion string
	dialErr       error
	waitExitErr   error
	closeErr      error
	closeCalls    int
}

func (f *fakeWindowsBuildVM) WaitReady(context.Context, time.Duration, time.Duration) (string, error) {
	return f.helperVersion, nil
}

func (f *fakeWindowsBuildVM) Dial(context.Context) (net.Conn, error) {
	return nil, f.dialErr
}

func (f *fakeWindowsBuildVM) WaitExit(context.Context, time.Duration) error {
	return f.waitExitErr
}

func (f *fakeWindowsBuildVM) Close() error {
	f.closeCalls++
	return f.closeErr
}

func TestProvisionAndShutdownWindowsVMReportsCleanupFailure(t *testing.T) {
	t.Parallel()
	provisionErr := errors.New("guest helper unreachable")
	terminateStopErr := errors.New("hcsrt: the exit of the compute system is not confirmed: image build VM test: terminate: access denied; wait for exit: context deadline exceeded")
	exitConfirmStopErr := errors.New("hcsrt: the exit of the compute system is not confirmed: image build VM test: context deadline exceeded")
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "terminate failure", closeErr: terminateStopErr},
		{name: "exit confirmation failure", closeErr: exitConfirmStopErr},
		{name: "confirmed stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			vm := &fakeWindowsBuildVM{helperVersion: "1.2.3", dialErr: provisionErr, closeErr: tc.closeErr}
			_, _, err := provisionAndShutdownWindowsVM(context.Background(), logger, vm, time.Now())
			if err == nil {
				t.Fatal("provisionAndShutdownWindowsVM = nil, want the provisioning failure")
			}
			if !strings.Contains(err.Error(), "guest command reg.exe") {
				t.Errorf("error = %q, want the provisioning failure", err)
			}
			if vm.closeCalls != 1 {
				t.Errorf("Close calls = %d, want 1", vm.closeCalls)
			}
			if tc.closeErr != nil {
				if !errors.Is(err, tc.closeErr) || !strings.Contains(err.Error(), "not confirmed") {
					t.Errorf("error = %q, want both the provisioning failure and the unconfirmed stop", err)
				}
				if strings.Contains(err.Error(), "stopped") {
					t.Errorf("error = %q, must not claim the VM stopped", err)
				}
				if !strings.Contains(logs.String(), "stop is unconfirmed") {
					t.Errorf("logs = %q, want the unconfirmed stop logged", logs.String())
				}
			} else {
				if errors.Is(err, terminateStopErr) || errors.Is(err, exitConfirmStopErr) || strings.Contains(err.Error(), "not confirmed") {
					t.Errorf("error = %q, want only the provisioning failure", err)
				}
				if strings.Contains(logs.String(), "unconfirmed") {
					t.Errorf("logs = %q, want no unconfirmed stop", logs.String())
				}
			}
		})
	}
}
