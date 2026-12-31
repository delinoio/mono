// SPDX-License-Identifier: Apache-2.0

//go:build linux

package agent

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

func startLinuxBackend(t *testing.T, script string) (*exec.Cmd, linuxBackend, *os.File) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	procgroup.Set(cmd)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	b := newBackend(cmd).(linuxBackend)
	t.Cleanup(func() {
		stopFixtureGroup(cmd)
		reader.Close()
	})
	return cmd, b, reader
}

// procState returns the state letter of pid, or 0 when /proc has no entry.
func procState(t *testing.T, pid int) byte {
	t.Helper()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := parseProcStat(data)
	if !ok {
		t.Fatalf("unparsable /proc stat %q", data)
	}
	return stat.state
}

func TestLinuxObserveKeepsTheLeaderAndMatchesTheReapedStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, script string
		want         Exit
	}{
		{"exit code", "exit 7", Exit{Code: 7}},
		{"zero", "exit 0", Exit{Code: 0}},
		{"killed by a signal", "kill -KILL $$", Exit{Code: -1, Signal: "killed"}},
		{"terminated by a signal", "kill -TERM $$", Exit{Code: -1, Signal: "terminated"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, b, _ := startLinuxBackend(t, tc.script)
			exit, observed, err := b.observe()
			if observed != observationRetained || err != nil {
				t.Fatal("observe did not retain the exited leader")
			}
			if exit != tc.want {
				t.Fatalf("observed exit = %+v, want %+v", exit, tc.want)
			}
			// The leader is a zombie: its PID stays reserved.
			if state := procState(t, b.pid); state != 'Z' {
				t.Fatalf("leader state = %q after observe, want a zombie", state)
			}
			b.release()
			if state := procState(t, b.pid); state != 0 {
				t.Fatalf("leader state = %q after release, want it reaped", state)
			}
			if reaped := exitOf(cmd.ProcessState); reaped != exit {
				t.Fatalf("observed exit %+v differs from the reaped exit %+v", exit, reaped)
			}
		})
	}
}

func TestLinuxOthersAliveDoesNotCountTheRetainedLeader(t *testing.T) {
	t.Parallel()
	// The tool stays in the group of the leader and prints its PID.
	_, b, out := startLinuxBackend(t, `sleep 60 & echo $!; exit 0`)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	tool, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	if _, observed, err := b.observe(); observed != observationRetained {
		t.Fatalf("observe did not retain the exited leader: %d, %v", observed, err)
	}
	if !b.othersAlive() {
		t.Fatal("othersAlive() = false with a live tool in the group")
	}
	if err := b.signal(syscall.SIGKILL); err != nil {
		t.Fatalf("signal the retained group: %v", err)
	}
	// The killed tool can stay a zombie until init reaps it. A zombie
	// does not count, and neither does the zombie leader.
	deadline := time.Now().Add(5 * time.Second)
	for b.othersAlive() {
		if time.Now().After(deadline) {
			t.Fatalf("othersAlive() still true after SIGKILL (tool state %q)", procState(t, tool))
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.release()
}

func TestLinuxEmptyGroupAfterNaturalExitFinishesEarly(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: the process-wide killGrace stays at its default so
	// that an early finish is distinguishable from an escalation.
	process, err := ExecProcess("sh", []string{"-c", "exit 3"}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { process.Stdout().(*os.File).Close() })
	started := time.Now()
	if exit := process.Wait(); exit != (Exit{Code: 3}) {
		t.Fatalf("exit = %+v, want code 3", exit)
	}
	select {
	case <-process.Kill():
	case <-time.After(killGrace / 2):
		t.Fatal("the stop of an empty group waited for the grace period")
	}
	if elapsed := time.Since(started); elapsed >= killGrace/2 {
		t.Fatalf("stop took %s, want an early finish", elapsed)
	}
}

func TestLinuxLeaderStaysReservedUntilTheGroupIsGone(t *testing.T) { //nolint:paralleltest // Not parallel: replaces killGrace.
	old := killGrace
	killGrace = time.Second
	defer func() { killGrace = old }()

	// The leader's exit starts group cleanup automatically. Keep it blocked
	// on stdin until the tool has installed its SIGTERM trap.
	script := `(trap '' TERM; echo ready; exec sleep 60 2>/dev/null) & read -r _; exit 5`
	process, err := ExecProcess("sh", []string{"-c", script}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	output := process.Stdout().(*os.File)
	defer output.Close()
	pid := process.(*execHandle).backend.(linuxBackend).pid
	if err := output.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		process.Stdin().Close()
		t.Fatal(err)
	}
	line, err := bufio.NewReader(output).ReadString('\n')
	process.Stdin().Close()
	if err != nil || line != "ready\n" {
		t.Fatalf("tool readiness = %q, %v", line, err)
	}
	if exit := process.Wait(); exit != (Exit{Code: 5}) {
		t.Fatalf("exit = %+v, want code 5", exit)
	}
	// The tool ignores SIGTERM, so the cleanup waits for the grace period.
	// The exited leader is a zombie for that whole time.
	stopped := process.Kill()
	for range 5 {
		select {
		case <-stopped:
			t.Fatal("the stop ended before the grace period")
		case <-time.After(50 * time.Millisecond):
		}
		if state := procState(t, pid); state != 'Z' {
			t.Fatalf("leader state = %q during the cleanup, want a zombie", state)
		}
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop did not complete")
	}
	if state := procState(t, pid); state != 0 {
		t.Fatalf("leader state = %q after the stop, want it reaped", state)
	}
}

// procEntry is one entry of a scripted process table: what the process group
// read and the stat read return for it.
type procEntry struct {
	pgid    int
	pgidErr error
	stat    string
	statErr error
}

// aliveIn is a process in group pgrp with the given state letter.
func aliveIn(pid int, state byte, pgrp int) procEntry {
	return startedIn(pid, state, pgrp, 100)
}

// startedIn is aliveIn for a process that started at the given time. Two
// entries with one PID and different start times are different processes.
func startedIn(pid int, state byte, pgrp int, start uint64) procEntry {
	return procEntry{pgid: pgrp, stat: statRecord(pid, state, pgrp, 1, start)}
}

// ended is a process that ends before the read of its group.
func ended() procEntry { return procEntry{pgidErr: syscall.ESRCH} }

// endedMember is a process of group pgrp that ends after the read of its group
// and before the read of its state.
func endedMember(pgrp int) procEntry { return procEntry{pgid: pgrp, statErr: os.ErrNotExist} }

// scriptedProc is a procReader whose table changes between listings. Each
// list call starts the next pass, and a pass maps an entry name to its entry.
type scriptedProc struct {
	mu     sync.Mutex
	passes func(n int) map[string]procEntry // n counts the list calls from 1
	n      int
	cur    map[string]procEntry
}

func (p *scriptedProc) list() ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	p.cur = p.passes(p.n)
	names := make([]string, 0, len(p.cur))
	for name := range p.cur {
		names = append(names, name)
	}
	return names, nil
}

func (p *scriptedProc) pgid(pid int) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.cur[strconv.Itoa(pid)]
	if !ok {
		return 0, syscall.ESRCH
	}
	return entry.pgid, entry.pgidErr
}

func (p *scriptedProc) stat(name string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry := p.cur[name]
	if entry.statErr != nil {
		return nil, entry.statErr
	}
	return []byte(entry.stat), nil
}

func (p *scriptedProc) scans() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

// statRecord builds a /proc stat record of a process in process group pgrp,
// up to the start time (field 22).
func statRecord(pid int, state byte, pgrp, threads int, start uint64) string {
	return strconv.Itoa(pid) + " (tool) " + string(state) + " 1 " + strconv.Itoa(pgrp) +
		strings.Repeat(" 0", 14) + " " + strconv.Itoa(threads) + " 0 " + strconv.FormatUint(start, 10)
}

const fakeLeader = 4000

func fakeBackendOf(proc procReader) linuxBackend {
	return linuxBackend{unixBackend: unixBackend{pid: fakeLeader}, proc: proc}
}

func table(entries map[int]procEntry) map[string]procEntry {
	out := make(map[string]procEntry, len(entries))
	for pid, entry := range entries {
		out[strconv.Itoa(pid)] = entry
	}
	return out
}

func TestLinuxOthersAliveRescansWhenAMemberEndsDuringTheScan(t *testing.T) {
	t.Parallel()
	// Pass 1: the member that forks the tool ends before the read of its
	// group, and the listing holds no child. Pass 2 lists the child, which now
	// belongs to the group.
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n == 1 {
			return table(map[int]procEntry{4100: ended(), 4200: aliveIn(4200, 'S', 1)})
		}
		return table(map[int]procEntry{4101: aliveIn(4101, 'S', fakeLeader), 4200: aliveIn(4200, 'S', 1)})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false although the child of the vanished member runs")
	}
	if got := proc.scans(); got != 2 {
		t.Fatalf("scans = %d, want 2", got)
	}
}

func TestLinuxOthersAliveRescansWhenAMemberEndsBeforeItsStateRead(t *testing.T) {
	t.Parallel()
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n == 1 {
			return table(map[int]procEntry{4100: endedMember(fakeLeader)})
		}
		return table(map[int]procEntry{4101: aliveIn(4101, 'S', fakeLeader)})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false although the child of the ended member runs")
	}
}

func TestLinuxOthersAliveRescansWhenAZombieMemberAppearsDuringTheScan(t *testing.T) {
	t.Parallel()
	// The member exits after the listing: its read finds a zombie, while the
	// listing missed the child that it forked before.
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n == 1 {
			return table(map[int]procEntry{4100: aliveIn(4100, 'Z', fakeLeader)})
		}
		return table(map[int]procEntry{
			4100: aliveIn(4100, 'Z', fakeLeader),
			4101: aliveIn(4101, 'S', fakeLeader),
		})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false although the zombie member left a running child")
	}
}

func TestLinuxOthersAliveFinishesAfterAQuietRescan(t *testing.T) {
	t.Parallel()
	// An unrelated process ends during pass 1. Pass 2 sees no change and no
	// live member, so the group is empty after exactly two scans.
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n == 1 {
			return table(map[int]procEntry{4300: ended(), 4200: aliveIn(4200, 'S', 1)})
		}
		return table(map[int]procEntry{4200: aliveIn(4200, 'S', 1)})
	}}
	if fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = true for an empty group")
	}
	if got := proc.scans(); got != 2 {
		t.Fatalf("scans = %d, want 2", got)
	}
}

func TestLinuxOthersAliveEmptyAndZombieOnlyGroupsFinishQuickly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		pass  map[int]procEntry
		scans int
	}{
		{"empty", map[int]procEntry{4200: aliveIn(4200, 'S', 1)}, 1},
		// A zombie that the previous pass already saw cannot fork anymore.
		{"zombie only", map[int]procEntry{
			4100: aliveIn(4100, 'Z', fakeLeader),
			4101: aliveIn(4101, 'X', fakeLeader),
			4200: aliveIn(4200, 'S', 1),
		}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proc := &scriptedProc{passes: func(int) map[string]procEntry { return table(tc.pass) }}
			if fakeBackendOf(proc).othersAlive() {
				t.Fatal("othersAlive() = true")
			}
			if got := proc.scans(); got != tc.scans {
				t.Fatalf("scans = %d, want %d", got, tc.scans)
			}
		})
	}
}

func TestLinuxOthersAliveCountsWorkersAfterTheMainThreadExits(t *testing.T) {
	t.Parallel()
	const pid = 4100
	proc := &scriptedProc{passes: func(int) map[string]procEntry {
		return table(map[int]procEntry{
			pid: {pgid: fakeLeader, stat: statRecord(pid, 'Z', fakeLeader, 2, 100)},
		})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false while the zombie main thread still has a worker")
	}
}

func TestLinuxOthersAliveStaysTrueWhenEntriesKeepEndingBeyondTheBound(t *testing.T) {
	t.Parallel()
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		// Every pass loses a process that no earlier pass saw.
		return table(map[int]procEntry{4300 + n: ended()})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false although every scan lost an entry")
	}
	if got := proc.scans(); got != maxGroupScans {
		t.Fatalf("scans = %d, want the bound %d", got, maxGroupScans)
	}
}

func TestLinuxOthersAliveUnreadableMemberStateKeepsTheGroup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		entry procEntry
	}{
		{"unknown format", procEntry{pgid: fakeLeader, stat: "garbage"}},
		{"read error", procEntry{pgid: fakeLeader, statErr: syscall.EACCES}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proc := &scriptedProc{passes: func(int) map[string]procEntry {
				return table(map[int]procEntry{4100: tc.entry})
			}}
			if !fakeBackendOf(proc).othersAlive() {
				t.Fatal("othersAlive() = false for a member whose state cannot be read")
			}
		})
	}
}

func TestLinuxOthersAliveIgnoresAProcessWhoseGroupCannotBeRead(t *testing.T) {
	t.Parallel()
	proc := &scriptedProc{passes: func(int) map[string]procEntry {
		return table(map[int]procEntry{4100: {pgidErr: syscall.EPERM}})
	}}
	if fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = true for a process with an unreadable group")
	}
}

func TestLinuxOthersAliveIgnoresTheEndOfAProcessThatAnEarlierScanSettled(t *testing.T) {
	t.Parallel()
	// Pass 1 sees a zombie member (new, so the pass repeats) and an unrelated
	// process. Neither can fork a member. Pass 2 finds both gone, which is not
	// a change: the unrelated one ended, and init reaped the zombie.
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n == 1 {
			return table(map[int]procEntry{
				4100: aliveIn(4100, 'Z', fakeLeader),
				4200: aliveIn(4200, 'S', 1),
			})
		}
		return table(map[int]procEntry{4100: ended(), 4200: ended()})
	}}
	if fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = true for a group that holds only a reaped zombie")
	}
	if got := proc.scans(); got != 2 {
		t.Fatalf("scans = %d, want 2", got)
	}
}

func TestLinuxOthersAliveRescansWhenAnEntryEndsInALaterScanToo(t *testing.T) {
	t.Parallel()
	// A relay of members: each scan loses the member that it listed, and only
	// the scan after it sees the successor.
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		if n <= 3 {
			return table(map[int]procEntry{4100 + n: ended()})
		}
		return table(map[int]procEntry{4200: aliveIn(4200, 'S', fakeLeader)})
	}}
	if !fakeBackendOf(proc).othersAlive() {
		t.Fatal("othersAlive() = false although the relay continues")
	}
	if got := proc.scans(); got != 4 {
		t.Fatalf("scans = %d, want 4", got)
	}
}

func TestLinuxOthersAliveReadsAReusedProcessIDAgain(t *testing.T) {
	t.Parallel()
	// The first pass of each case sees PID 4100 as a process that cannot fork
	// a member. A later pass finds another process with that PID.
	for _, tc := range []struct {
		name   string
		passes []map[int]procEntry // the last one repeats
	}{
		{"outside process, then a live member", []map[int]procEntry{
			{4100: aliveIn(4100, 'S', 1), 4300: ended()},
			{4100: startedIn(4100, 'S', fakeLeader, 200)},
		}},
		{"zombie member, then a live member", []map[int]procEntry{
			{4100: aliveIn(4100, 'Z', fakeLeader)},
			{4100: startedIn(4100, 'S', fakeLeader, 200)},
		}},
		// The second zombie can have left a child that the listing of its
		// pass missed.
		{"zombie member, then another zombie member", []map[int]procEntry{
			{4100: aliveIn(4100, 'Z', fakeLeader)},
			{4100: startedIn(4100, 'Z', fakeLeader, 200)},
			{4100: startedIn(4100, 'Z', fakeLeader, 200), 4101: aliveIn(4101, 'S', fakeLeader)},
		}},
		{"outside process, then a member that ends before its state read", []map[int]procEntry{
			{4100: aliveIn(4100, 'S', 1), 4300: ended()},
			{4100: endedMember(fakeLeader)},
			{4101: aliveIn(4101, 'S', fakeLeader)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proc := &scriptedProc{passes: func(n int) map[string]procEntry {
				return table(tc.passes[min(n, len(tc.passes))-1])
			}}
			if !fakeBackendOf(proc).othersAlive() {
				t.Fatal("othersAlive() = false with a live member behind a reused PID")
			}
			if got := proc.scans(); got != len(tc.passes) {
				t.Fatalf("scans = %d, want %d", got, len(tc.passes))
			}
		})
	}
}

func TestLinuxParseProcStatReadsTheThreadCountAndStartTime(t *testing.T) {
	t.Parallel()
	// The command name holds spaces and parentheses.
	record := "4100 (a) b (c) S 1 4000 4000 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 3 0 987654 2654208 160 0"
	stat, ok := parseProcStat([]byte(record))
	want := procStat{state: 'S', pgrp: 4000, threads: 3, start: 987654}
	if !ok || stat != want {
		t.Fatalf("parseProcStat() = %+v, %t, want %+v", stat, ok, want)
	}
}

// recordingBackend records the signals that reach the real group.
type recordingBackend struct {
	linuxBackend
	mu      sync.Mutex
	signals []syscall.Signal
	onTerm  func()
}

func (b *recordingBackend) signal(sig syscall.Signal) error {
	b.mu.Lock()
	b.signals = append(b.signals, sig)
	onTerm := b.onTerm
	b.mu.Unlock()
	if sig == syscall.SIGTERM && onTerm != nil {
		onTerm()
	}
	return b.linuxBackend.signal(sig)
}

func (b *recordingBackend) sent() []syscall.Signal {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]syscall.Signal(nil), b.signals...)
}

func newRecordingBackend(t *testing.T, proc procReader) *recordingBackend {
	t.Helper()
	// The leader exits at once; its zombie keeps the group alive for signals.
	_, real, _ := startLinuxBackend(t, "exit 0")
	real.proc = proc
	return &recordingBackend{linuxBackend: real}
}

func waitStopped(t *testing.T, process *execProcess, what string) {
	t.Helper()
	select {
	case <-process.Kill():
	case <-time.After(10 * time.Second):
		t.Fatalf("the stop did not complete: %s", what)
	}
}

func TestLinuxInitialCleanupCheckKeepsAMemberStartedDuringTheScan(t *testing.T) {
	t.Parallel()
	var pgrp atomic.Int64 // the real leader PID, which names the group
	var terminated atomic.Bool
	proc := &scriptedProc{passes: func(n int) map[string]procEntry {
		leader := int(pgrp.Load())
		switch {
		case terminated.Load():
			return table(nil)
		case n == 1:
			// The forking member ends during the first scan of the cleanup.
			return table(map[int]procEntry{leader + 10: ended()})
		}
		return table(map[int]procEntry{leader + 11: aliveIn(leader+11, 'S', leader)})
	}}
	backend := newRecordingBackend(t, proc)
	pgrp.Store(int64(backend.pid))
	backend.onTerm = func() { terminated.Store(true) }
	process := newExecProcess(backend)
	process.Wait()
	waitStopped(t, process, "initial check")
	if got := backend.sent(); len(got) == 0 || got[0] != syscall.SIGTERM {
		t.Fatalf("signals = %v, want the cleanup to start with SIGTERM", got)
	}
}

func TestLinuxPeriodicCleanupCheckKeepsAMemberStartedDuringTheScan(t *testing.T) {
	t.Parallel()
	var pgrp atomic.Int64
	var gone atomic.Bool
	var sigterm atomic.Int64 // scans at the SIGTERM
	proc := &scriptedProc{}
	proc.passes = func(n int) map[string]procEntry {
		leader := int(pgrp.Load())
		switch {
		case gone.Load():
			return table(nil)
		case sigterm.Load() == 0:
			// The initial check finds a member.
			return table(map[int]procEntry{leader + 10: aliveIn(leader+10, 'S', leader)})
		case n%2 == 1:
			// Every periodic check loses the forking member and finds
			// only its child in the following scan.
			return table(map[int]procEntry{leader + 10: ended()})
		}
		return table(map[int]procEntry{leader + 11: aliveIn(leader+11, 'S', leader)})
	}
	backend := newRecordingBackend(t, proc)
	pgrp.Store(int64(backend.pid))
	backend.onTerm = func() { sigterm.Store(int64(proc.scans()) + 1) }
	process := newExecProcess(backend)
	process.Wait()
	stopped := process.Kill()
	// Several periodic checks pass; each one needs its rescan to see the
	// child, so the cleanup must stay active.
	select {
	case <-stopped:
		t.Fatalf("the cleanup completed with a live descendant (signals %v)", backend.sent())
	case <-time.After(6 * groupPollInterval):
	}
	gone.Store(true)
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the stop did not complete after the descendant ended")
	}
}
