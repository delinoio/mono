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
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
)

func TestSelectEdition(t *testing.T) {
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
			t.Errorf("selectEdition(%q) = %+v, nil; want an error", "windows 11 pro", got)
		}
	})
}

func TestParseImageList(t *testing.T) {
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
	for typ, want := range map[string][2]int64{"Client": {2, 4096}, "Server": {1, 2048}, "Server Core": {1, 1024}} {
		cpus, mem := guestMinimums(typ)
		if int64(cpus) != want[0] || mem != want[1] {
			t.Errorf("%s: %d vCPUs %d MiB", typ, cpus, mem)
		}
	}
}

func TestRandomPassword(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		p, err := randomPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != passwordLength || seen[p] {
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
				if c.AdminPassword != password || c.LocalAccount != guestLocalAccount {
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
}

func TestDiskpartScript(t *testing.T) {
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

func TestRunGuestDeadline(t *testing.T) {
	for _, tc := range []struct {
		name         string
		buildTimeout time.Duration
		wantWait     time.Duration
		wantError    string
	}{
		{
			name:         "earlier build deadline with a custom cause",
			buildTimeout: time.Second,
			wantWait:     time.Second,
			wantError:    "imagebuild: guest command reg.exe: build deadline expired while waiting for the guest result: receive: context deadline exceeded",
		},
		{
			name:      "command deadline",
			wantWait:  5 * time.Minute,
			wantError: "imagebuild: guest command reg.exe: no result within 5m0s: receive: context deadline exceeded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.buildTimeout != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeoutCause(ctx, tc.buildTimeout, errors.New("build timer expired"))
					defer cancel()
				}
				var rpcErr error
				start := time.Now()
				run := func(ctx context.Context, _ []string) (int64, error) {
					<-ctx.Done()
					rpcErr = fmt.Errorf("receive: %w", ctx.Err())
					return 0, rpcErr
				}
				err := runGuest(ctx, run, []string{filepath.Join("Windows", "System32", "reg.exe")})
				if got := time.Since(start); got != tc.wantWait {
					t.Errorf("waited %v, want %v", got, tc.wantWait)
				}
				if err == nil || err.Error() != tc.wantError {
					t.Errorf("runGuest error = %v, want %q", err, tc.wantError)
				}
				if !errors.Is(err, rpcErr) || !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("runGuest error = %v, want it to wrap the RPC deadline error %v", err, rpcErr)
				}
			})
		})
	}
}

func TestRunGuestResult(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cancelParent bool
		code         int64
		rpcErr       error
		wantCause    error
		wantError    string
	}{
		{
			name:      "independent dial deadline",
			rpcErr:    &guestclient.DialError{Err: context.DeadlineExceeded},
			wantCause: context.DeadlineExceeded,
			wantError: "imagebuild: guest command reg.exe: dial guest helper: context deadline exceeded",
		},
		{
			name:      "independent RPC deadline",
			rpcErr:    fmt.Errorf("receive: %w", context.DeadlineExceeded),
			wantCause: context.DeadlineExceeded,
			wantError: "imagebuild: guest command reg.exe: receive: context deadline exceeded",
		},
		{
			name:         "parent cancellation",
			cancelParent: true,
			wantCause:    context.Canceled,
			wantError:    "imagebuild: guest command reg.exe: receive: context canceled",
		},
		{
			name:      "ordinary RPC failure",
			rpcErr:    errors.New("connection closed"),
			wantError: "imagebuild: guest command reg.exe: connection closed",
		},
		{
			name:      "nonzero exit",
			code:      7,
			wantError: "imagebuild: guest command reg.exe exited with 7",
		},
		{name: "successful exit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			command := []string{filepath.Join("Windows", "System32", "reg.exe"), "add"}
			rpcErr := tc.rpcErr
			run := func(ctx context.Context, args []string) (int64, error) {
				if !slices.Equal(args, command) {
					t.Errorf("command = %q, want %q", args, command)
				}
				if tc.cancelParent {
					cancel()
					rpcErr = fmt.Errorf("receive: %w", ctx.Err())
				}
				return tc.code, rpcErr
			}
			err := runGuest(parent, run, command)
			if tc.wantError == "" {
				if err != nil {
					t.Errorf("runGuest error = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tc.wantError {
				t.Errorf("runGuest error = %v, want %q", err, tc.wantError)
			}
			if rpcErr != nil && errors.Unwrap(err) != rpcErr {
				t.Errorf("runGuest error = %v, want it to wrap the original RPC error directly", err)
			}
			if tc.wantCause != nil && !errors.Is(err, tc.wantCause) {
				t.Errorf("runGuest error = %v, want it to match %v", err, tc.wantCause)
			}
		})
	}
}
