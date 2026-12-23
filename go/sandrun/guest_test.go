// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestAppendGuestStderr(t *testing.T) {
	const limit = 65_536
	chunks := [][]byte{
		bytes.Repeat([]byte("A"), 32<<10),
		bytes.Repeat([]byte("B"), 24<<10),
		bytes.Repeat([]byte("C"), 16<<10),
		[]byte("FINAL-TRANSFER-ERROR\n"),
		bytes.Repeat([]byte("0123456789"), 7_000),
		nil,
		[]byte("after oversized event\n"),
		bytes.Repeat([]byte("D"), limit),
	}
	var delivered []byte
	var capture guestStderrCapture
	for i, chunk := range chunks {
		delivered = append(delivered, chunk...)
		capture.append(chunk)
		tail := capture.tail
		want := delivered[max(len(delivered)-limit, 0):]
		if !bytes.Equal(tail, want) {
			t.Fatalf("event %d: captured %d bytes, want the last %d bytes in stream order", i, len(tail), len(want))
		}
	}
}

func TestRunGuestStderr(t *testing.T) {
	const message = "sandrun: the guest probe command exited with code 1"
	const marker = "FINAL-TRANSFER-ERROR"
	exactLimit := "é" + strings.Repeat("a", 1998)
	splitCapture := "éTAIL" + strings.Repeat(" ", 65_531)
	for _, tc := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name: "long",
			chunks: []string{
				strings.Repeat("A", 32<<10), strings.Repeat("B", 24<<10),
				strings.Repeat("C", 16<<10), marker + "\n",
			},
			want: message + ": ..." + strings.Repeat("C", 2000-len(marker)) + marker,
		},
		{
			name:   "short",
			chunks: []string{" \t short diagnostic \n"},
			want:   message + ": short diagnostic",
		},
		{
			name:   "short UTF-8",
			chunks: []string{"\u3000café\n"},
			want:   message + ": café",
		},
		{
			name:   "split excerpt boundary",
			chunks: []string{"é" + strings.Repeat("a", 1999)},
			want:   message + ": ..." + strings.Repeat("a", 1999),
		},
		{
			name:   "split capture boundary in one event",
			chunks: []string{splitCapture},
			want:   message + ": ...TAIL",
		},
		{
			name:   "split capture boundary across events",
			chunks: []string{splitCapture[:1], splitCapture[1:4], splitCapture[4:]},
			want:   message + ": ...TAIL",
		},
		{
			name:   "exact excerpt limit",
			chunks: []string{exactLimit},
			want:   message + ": " + exactLimit,
		},
		{
			name:   "excerpt boundary at character start",
			chunks: []string{"x" + exactLimit},
			want:   message + ": ..." + exactLimit,
		},
		{
			name:   "dropped prefix with short padded diagnostic",
			chunks: []string{strings.Repeat("A", 70_000), strings.Repeat(" ", 70_000) + " \t short diagnostic \n"},
			want:   message + ": ...short diagnostic",
		},
		{
			name:   "dropped prefix with short UTF-8 diagnostic",
			chunks: []string{strings.Repeat("A", 1_000), strings.Repeat(" ", 66_000) + "\u3000café\n"},
			want:   message + ": ...café",
		},
		{
			name:   "complete capture at the raw limit",
			chunks: []string{"short diagnostic" + strings.Repeat(" ", 65_536-len("short diagnostic"))},
			want:   message + ": short diagnostic",
		},
		{
			name: "dropped early diagnostic with ASCII padding",
			chunks: []string{
				"early diagnostic\n", strings.Repeat(" ", 64<<10), "final line\n",
			},
			want: message + ": ...final line",
		},
		{
			name:   "dropped early diagnostic in one event",
			chunks: []string{"early diagnostic\n" + strings.Repeat(" ", 64<<10) + "final line\n"},
			want:   message + ": ...final line",
		},
		{
			name:   "exact capture limit with leading whitespace",
			chunks: []string{strings.Repeat(" ", 65_536-len("final line\n")) + "final line\n"},
			want:   message + ": final line",
		},
		{
			name:   "dropped whitespace only before diagnostic",
			chunks: []string{strings.Repeat(" ", 70_000), "final line\n"},
			want:   message + ": final line",
		},
		{
			name: "whitespace character split across two discards",
			chunks: []string{
				"\u3000" + strings.Repeat(" ", 65_533), "xy", "z", " short diagnostic\n",
			},
			want: message + ": xyz short diagnostic",
		},
		{
			name: "whitespace character split across three discards",
			chunks: []string{
				"\u3000" + strings.Repeat(" ", 65_533), "x", "y", "z", " short diagnostic\n",
			},
			want: message + ": xyz short diagnostic",
		},
		{
			name: "whitespace character split across discards in one event",
			chunks: []string{
				"\u3000" + strings.Repeat(" ", 65_533), " ", strings.Repeat(" ", 65_536) + "short diagnostic\n",
			},
			want: message + ": short diagnostic",
		},
		{
			name: "text character split across discards",
			chunks: []string{
				"é" + strings.Repeat(" ", 65_534), "x", "y", " short diagnostic\n",
			},
			want: message + ": ...xy short diagnostic",
		},
		{
			name: "invalid UTF-8 split across discards",
			chunks: []string{
				"\xe3\x80" + strings.Repeat(" ", 65_534), "x", "y", " short diagnostic\n",
			},
			want: message + ": ...xy short diagnostic",
		},
		{
			name:   "split no-break space then complete diagnostic in one event",
			chunks: []string{"\u00a0" + strings.Repeat(" ", 65_530) + "error"},
			want:   message + ": error",
		},
		{
			name:   "split no-break space then complete diagnostic across events",
			chunks: []string{"\u00a0"[:1], "\u00a0"[1:] + strings.Repeat(" ", 65_530), "er", "ror"},
			want:   message + ": error",
		},
		{
			name:   "split ideographic space then complete diagnostic in one event",
			chunks: []string{"\u3000" + strings.Repeat(" ", 65_527) + "last ok\n"},
			want:   message + ": last ok",
		},
		{
			name:   "split ideographic space then complete diagnostic across events",
			chunks: []string{"\u3000"[:2], "\u3000"[2:] + strings.Repeat(" ", 65_527), "last", " ok\n"},
			want:   message + ": last ok",
		},
		{
			name:   "aligned capture boundary after whitespace",
			chunks: []string{"\u3000" + strings.Repeat(" ", 65_528) + "last ok\n"},
			want:   message + ": last ok",
		},
		{
			name:   "split no-break space after dropped text",
			chunks: []string{"early\u00a0" + strings.Repeat(" ", 65_530) + "error"},
			want:   message + ": ...error",
		},
		{
			name:   "split non-whitespace character then complete diagnostic",
			chunks: []string{"é" + strings.Repeat(" ", 65_530) + "error"},
			want:   message + ": ...error",
		},
		{
			name:   "split invalid UTF-8 then complete diagnostic",
			chunks: []string{"\xe3\x80" + strings.Repeat(" ", 65_530) + "error"},
			want:   message + ": ...error",
		},
		{
			name:   "exact excerpt limit after split whitespace",
			chunks: []string{"\u00a0" + strings.Repeat(" ", 65_535-len(exactLimit)) + exactLimit},
			want:   message + ": " + exactLimit,
		},
		{
			name:   "excerpt boundary after split whitespace",
			chunks: []string{"\u00a0" + strings.Repeat(" ", 65_534-len(exactLimit)) + "x" + exactLimit},
			want:   message + ": ..." + exactLimit,
		},
		{name: "empty", want: message},
		{name: "whitespace only", chunks: []string{" \t\u3000\n"}, want: message},
		{
			name:   "whitespace only with split capture",
			chunks: []string{"\u3000" + strings.Repeat(" ", 65_534)},
			want:   message,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newExecRetryFixture(t, func(_ context.Context, _ int, send func(*sandrunv1.DevSessionExecEvent) error) error {
				if err := send(retryStarted); err != nil {
					return err
				}
				var offset int64
				for _, chunk := range tc.chunks {
					if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{
						Stderr: &sandrunv1.DevSessionExecOutput{Offset: offset, Data: []byte(chunk)},
					}}); err != nil {
						return err
					}
					offset += int64(len(chunk))
				}
				return send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
					Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 1}},
				}})
			})
			session := &sandrunv1.DevSession{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX}
			r, err := c.runGuest(t.Context(), session, opProbe, nil)
			if err != nil {
				t.Fatal(err)
			}
			delivered := strings.Join(tc.chunks, "")
			want := delivered[max(len(delivered)-65_536, 0):]
			if string(r.stderr) != want {
				t.Errorf("captured %d stderr bytes, want the last %d bytes in stream order", len(r.stderr), len(want))
			}
			var failure *connect.Error
			if err := r.failure(opProbe); !errors.As(err, &failure) || failure.Code() != connect.CodeInternal {
				t.Fatalf("expected an internal Connect error, got %v", err)
			}
			if got := failure.Message(); !utf8.ValidString(got) || got != tc.want {
				t.Errorf("probe failure = %q, want valid UTF-8 %q", got, tc.want)
			}
		})
	}
}

func TestGuestCommandsAndPathsWorkingDirectory(t *testing.T) {
	windows := sandrunv1.GuestOs_GUEST_OS_WINDOWS
	for _, tc := range []struct {
		os        sandrunv1.GuestOs
		workspace string
		want      string
	}{
		{sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/dev/work", "/"},
		{sandrunv1.GuestOs_GUEST_OS_MACOS, "/Users/dev/work", "/"},
		{windows, `C:\work`, `C:\`},
		{windows, `D:\a\b\`, `D:\`},
		{windows, `c:\work`, `c:\`},
		{windows, `C:work`, ""},
		{windows, `\\host\share\work`, ""},
		{windows, `1:\work`, ""},
		{windows, "", ""},
	} {
		if got := guestRoot(&sandrunv1.DevSession{GuestOs: tc.os, WorkspacePath: tc.workspace}); got != tc.want {
			t.Errorf("guest root for %s workspace %q = %q, want %q", tc.os, tc.workspace, got, tc.want)
		}
	}
}

func TestGuestCommandsAndPathsResolve(t *testing.T) {
	windows := &sandrunv1.DevSession{GuestOs: sandrunv1.GuestOs_GUEST_OS_WINDOWS, WorkspacePath: `C:\work`}
	linux := &sandrunv1.DevSession{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, WorkspacePath: "/work"}
	for _, tc := range []struct {
		name    string
		session *sandrunv1.DevSession
		path    string
		want    string
	}{
		{"UNC backslashes", windows, `\\buildhost\share\results.txt`, `\\buildhost\share\results.txt`},
		{"UNC forward slashes", windows, "//buildhost/share/results.txt", "//buildhost/share/results.txt"},
		{"UNC forward slash then backslash", windows, `/\buildhost/share/results.txt`, `/\buildhost/share/results.txt`},
		{"UNC backslash then forward slash", windows, `\/buildhost/share/results.txt`, `\/buildhost/share/results.txt`},
		{"drive root", windows, "D:/out/results.txt", "D:/out/results.txt"},
		{"root local device drive backslash", windows, `\??\C:\out\results.txt`, `\??\C:\out\results.txt`},
		{"root local device drive forward slash", windows, `\??\D:/out/results.txt`, `\??\D:/out/results.txt`},
		{"root local device without drive", windows, `\??\out\results.txt`, `C:\work\\??\out\results.txt`},
		{"root local device drive without root", windows, `\??\C:out.txt`, `C:\work\\??\C:out.txt`},
		{"root local device on POSIX", linux, `\??\C:\out\results.txt`, `/work/\??\C:\out\results.txt`},
		{"Windows workspace relative", windows, "out/results.txt", `C:\work\out\results.txt`},
		{"single forward slash", windows, "/out/results.txt", `C:\work\out\results.txt`},
		{"single backslash", windows, `\out\results.txt`, `C:\work\\out\results.txt`},
		{"POSIX absolute", linux, "/var/results.txt", "/var/results.txt"},
		{"POSIX workspace relative", linux, "results.txt", "/work/results.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := guestResolve(tc.session, tc.path); got != tc.want {
				t.Errorf("guestResolve(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// TestWindowsProbeScriptReadsHiddenEntries checks the form of the Windows
// probe script on every host. Get-Item reports a file with the Hidden or
// System attribute as not found unless it has -Force, so the size reads
// must use it. The Windows tests run the script against a hidden file.
func TestWindowsProbeScriptReadsHiddenEntries(t *testing.T) {
	script := windowsScripts[opProbe]
	var reads int
	for _, line := range strings.Split(script, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || !strings.Contains(line, "Get-Item") {
			continue
		}
		reads++
		if !strings.Contains(line, "Get-Item -LiteralPath") || !strings.Contains(line, " -Force)") {
			t.Errorf("probe Get-Item call without -Force: %q", strings.TrimSpace(line))
		}
	}
	if reads != 2 {
		t.Errorf("probe script has %d Get-Item calls, want the archive size and the file size", reads)
	}
}

// TestGuestCommandsFitWindowsCommandLine checks that each Windows guest
// command fits in the 32,767 characters of a CreateProcessW command line,
// which the base64 form of a script reaches at about 12,000 characters.
func TestGuestCommandsFitWindowsCommandLine(t *testing.T) {
	const limit = 32767
	for op := range windowsScripts {
		cmd, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_WINDOWS, op)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(strings.Join(cmd, " ")); n >= limit {
			t.Errorf("the %s command has %d characters, want fewer than %d", op, n, limit)
		}
	}
}
