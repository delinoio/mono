// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0
}

func checkMacOSMarker(step, out string, exited *ownsandv1.ExecExited) error {
	if out != "state\n" || !execSucceeded(exited) {
		return fmt.Errorf("%s marker read failed: output %q, terminal event %v", step, out, exited)
	}
	return nil
}

func checkSandboxState(operation string, entry *ownsandv1.SandboxStateEntry, err error, want ownsandv1.SandboxState) error {
	var state any = "<nil>"
	if entry != nil {
		state = entry.GetState()
	}
	if err != nil || entry == nil || entry.GetState() != want {
		return fmt.Errorf("%s returned state %v and error %v; want state %s", operation, state, err, want)
	}
	return nil
}

func checkPauseResumeLifecycle(
	pause func() (*ownsandv1.SandboxStateEntry, error),
	resume func() (*ownsandv1.SandboxStateEntry, error),
	readMarker func() error,
) error {
	entry, err := pause()
	if err := checkSandboxState("pause", entry, err, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED); err != nil {
		return err
	}
	entry, err = resume()
	if err := checkSandboxState("resume", entry, err, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING); err != nil {
		return err
	}
	return readMarker()
}

func TestCheckPauseResumeLifecycle(t *testing.T) {
	t.Parallel()
	stateEntry := func(state ownsandv1.SandboxState) *ownsandv1.SandboxStateEntry {
		return &ownsandv1.SandboxStateEntry{State: state}
	}
	tests := []struct {
		name         string
		pauseEntry   *ownsandv1.SandboxStateEntry
		pauseErr     error
		resumeEntry  *ownsandv1.SandboxStateEntry
		resumeErr    error
		wantResume   bool
		wantMarker   bool
		wantErrOp    string
		wantErrState string
	}{
		{name: "success", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), resumeEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), wantResume: true, wantMarker: true},
		{name: "pause still running", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), resumeEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), wantErrOp: "pause", wantErrState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING.String()},
		{name: "pause result missing", resumeEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), wantErrOp: "pause", wantErrState: "<nil>"},
		{name: "pause error", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), pauseErr: fmt.Errorf("pause failed"), wantErrOp: "pause", wantErrState: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING.String()},
		{name: "resume still paused", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), resumeEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), wantResume: true, wantErrOp: "resume", wantErrState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED.String()},
		{name: "resume result missing", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), wantResume: true, wantErrOp: "resume", wantErrState: "<nil>"},
		{name: "resume error", pauseEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), resumeEntry: stateEntry(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), resumeErr: fmt.Errorf("resume failed"), wantResume: true, wantErrOp: "resume", wantErrState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED.String()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resumeCalls, markerCalls := 0, 0
			err := checkPauseResumeLifecycle(
				func() (*ownsandv1.SandboxStateEntry, error) { return tc.pauseEntry, tc.pauseErr },
				func() (*ownsandv1.SandboxStateEntry, error) {
					resumeCalls++
					return tc.resumeEntry, tc.resumeErr
				},
				func() error { markerCalls++; return nil },
			)
			if tc.wantErrOp == "" {
				if err != nil {
					t.Fatalf("checkPauseResumeLifecycle() error = %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErrOp) || !strings.Contains(err.Error(), tc.wantErrState) || !strings.Contains(err.Error(), "error") {
				t.Fatalf("checkPauseResumeLifecycle() error = %v, want operation %q, state and error", err, tc.wantErrOp)
			}
			wantResume, wantMarker := 0, 0
			if tc.wantResume {
				wantResume = 1
			}
			if tc.wantMarker {
				wantMarker = 1
			}
			if resumeCalls != wantResume || markerCalls != wantMarker {
				t.Fatalf("resume calls = %d, marker calls = %d; want %d and %d", resumeCalls, markerCalls, wantResume, wantMarker)
			}
		})
	}
}

func TestCheckMacOSMarker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		out    string
		exited *ownsandv1.ExecExited
		wantOK bool
	}{
		{
			name:   "explicit zero exit",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}},
			wantOK: true,
		},
		{
			name:   "nonzero exit",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 7}},
		},
		{
			name:   "signal",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 15}},
		},
		{
			name:   "unset status",
			out:    "state\n",
			exited: &ownsandv1.ExecExited{},
		},
		{
			name:   "missing terminal event",
			out:    "state\n",
			exited: nil,
		},
		{
			name:   "wrong marker",
			out:    "wrong\n",
			exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, step := range []string{"after resume", "after matching-resource restore", "after cold boot"} {
				t.Run(step, func(t *testing.T) {
					err := checkMacOSMarker(step, tc.out, tc.exited)
					if tc.wantOK {
						if err != nil {
							t.Fatalf("checkMacOSMarker() error = %v", err)
						}
						return
					}
					if err == nil {
						t.Fatal("checkMacOSMarker() succeeded for an invalid result")
					}
					for _, want := range []string{step, fmt.Sprintf("%q", tc.out), fmt.Sprint(tc.exited)} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("checkMacOSMarker() error = %q, want it to contain %q", err, want)
						}
					}
				})
			}
		})
	}
}

var (
	macOSInterfaceHeader = regexp.MustCompile(`^([[:alnum:]_]+):[ \t]+flags=[[:xdigit:]]+<[^>]*>([[:space:]]|$)`)
	macOSEthernetName    = regexp.MustCompile(`^en[0-9]+$`)
)

func checkMacOSNoneInterfaces(out string, exited *ownsandv1.ExecExited) error {
	if !execSucceeded(exited) {
		return fmt.Errorf("NONE sandbox ifconfig -a failed: terminal event %q, output %q", exited, out)
	}
	var interfaceName string
	var sawLoopback bool
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if interfaceName == "" {
				return fmt.Errorf("NONE sandbox ifconfig -a has a detail before any interface header: %q (output %q)", line, out)
			}
			if fields[0] == "ether" {
				return fmt.Errorf("NONE sandbox has Ethernet interface %s: %q", interfaceName, out)
			}
			continue
		}
		header := macOSInterfaceHeader.FindStringSubmatch(line)
		if header == nil {
			return fmt.Errorf("NONE sandbox ifconfig -a has an invalid interface header: %q (output %q)", line, out)
		}
		interfaceName = header[1]
		// The enN name identifies an Ethernet device even when ifconfig omits ether.
		if macOSEthernetName.MatchString(interfaceName) {
			return fmt.Errorf("NONE sandbox has Ethernet interface %s: %q", interfaceName, out)
		}
		sawLoopback = sawLoopback || interfaceName == "lo0"
	}
	if !sawLoopback {
		return fmt.Errorf("NONE sandbox ifconfig -a is missing the lo0 interface: %q", out)
	}
	return nil
}

func TestCheckMacOSNoneInterfaces(t *testing.T) {
	t.Parallel()
	const guestMAC = "02:6f:73:6e:64:01"
	const loopback = "lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> mtu 16384\n" +
		"\tinet 127.0.0.1 netmask 0xff000000\n"
	const ethernet = "en0: flags=8822<BROADCAST,SMART,SIMPLEX,MULTICAST> mtu 1500\n"
	const tunnels = "gif0: flags=8010<POINTOPOINT,MULTICAST> mtu 1280\n" +
		"stf0: flags=0<> mtu 1280\n" +
		"utun0: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu 1500\n" +
		"\tinet6 fe80::1%utun0 prefixlen 64 scopeid 0x4\n"
	success := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}
	failure := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 1}}
	for _, tc := range []struct {
		name   string
		out    string
		exited *ownsandv1.ExecExited
		wantOK bool
	}{
		{name: "loopback", out: loopback, exited: success, wantOK: true},
		{name: "system tunnels", out: loopback + tunnels, exited: success, wantOK: true},
		{name: "empty output", exited: success},
		{name: "blank output", out: "\t \n", exited: success},
		{name: "missing listing", out: "ifconfig: no output\n", exited: success},
		{name: "missing loopback", out: tunnels, exited: success},
		{name: "malformed interface header", out: loopback + "en0: flags=\n", exited: success},
		{name: "detail before header", out: "\tinet 127.0.0.1 netmask 0xff000000\n" + loopback, exited: success},
		{name: "configured MAC", out: loopback + ethernet + "\tether " + guestMAC + "\n", exited: success},
		{name: "different MAC", out: loopback + ethernet + "\tether 02:00:00:00:00:02\n", exited: success},
		{name: "Ethernet without address", out: loopback + ethernet + "\tstatus: inactive\n", exited: success},
		{name: "Ethernet under another name", out: loopback + "bridge0: flags=8863<UP,BROADCAST,RUNNING> mtu 1500\n\tether 02:00:00:00:00:02\n", exited: success},
		{name: "nonzero exit", out: loopback, exited: failure},
		{name: "missing terminal event", out: loopback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkMacOSNoneInterfaces(tc.out, tc.exited)
			if (err == nil) != tc.wantOK {
				t.Errorf("checkMacOSNoneInterfaces() error = %v, want success = %t", err, tc.wantOK)
			}
		})
	}
}
