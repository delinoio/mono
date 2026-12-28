// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

const (
	// StopTimeout is the time that an agent process has to exit after its
	// stdin closed.
	StopTimeout = 5 * time.Second
	// CancelTimeout is the time that an agent has to end a cancelled turn.
	CancelTimeout = 10 * time.Second
	// StartTimeout limits the first messages of an agent process.
	StartTimeout = 30 * time.Second

	// drainTimeout is the time to read the remaining output after a process
	// ended. A child of the agent can keep the output open.
	drainTimeout = 2 * time.Second
	// maximumLine protects byoa from an agent that never ends its line.
	maximumLine = 256 << 20
)

// writeTimeout limits a write to an agent that does not read its input. A test
// changes it.
var writeTimeout = 30 * time.Second

// ErrLineTooLong reports an agent line above maximumLine.
var errLineTooLong = errors.New("the agent sent a line that is too long")

// StopReason is why byoa stopped an agent process, for the log.
type StopReason string

const (
	StopReplaced     StopReason = "replaced"
	StopIdle         StopReason = "idle"
	StopFinished     StopReason = "finished"
	StopCancelFailed StopReason = "cancel_failed"
	StopStartFailed  StopReason = "start_failed"
	StopBadOutput    StopReason = "bad_output"
	StopInputBlocked StopReason = "input_blocked"
	StopShutdown     StopReason = "shutdown"
	stopNone         StopReason = "none"
)

// ProcessOptions describes an agent process.
type ProcessOptions struct {
	Agent      byoav1.Agent
	Executable Executable
	// Version is the version of the executable, for the log. It is empty when
	// the version is unknown.
	Version   string
	Arguments []string
	// Directory is empty for a process that serves several directories.
	Directory string
	// Environment has additional `NAME=value` entries.
	Environment []string
	Log         *slog.Logger
}

// Process is an agent process that exchanges lines of JSON on stdin and
// stdout. Its stderr is discarded, because it can hold prompts and paths.
type Process struct {
	command *exec.Cmd
	log     *slog.Logger
	output  *os.File
	reader  *bufio.Reader

	writeMu sync.Mutex
	input   *os.File

	reasonMu sync.Mutex
	reason   StopReason

	exited chan struct{}
}

// StartProcess starts an agent process in its own process group.
func StartProcess(options ProcessOptions) (*Process, error) {
	childInput, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	output, childOutput, err := os.Pipe()
	if err != nil {
		_, _ = childInput.Close(), input.Close()
		return nil, err
	}
	command := exec.Command(options.Executable.Path, options.Arguments...)
	command.Dir = options.Directory
	command.Env = environment(options.Executable.Path, options.Environment)
	command.Stdin = childInput
	command.Stdout = childOutput
	procgroup.Set(command)
	err = command.Start()
	_, _ = childInput.Close(), childOutput.Close()
	if err != nil {
		_, _ = input.Close(), output.Close()
		return nil, err
	}
	p := &Process{
		command: command,
		log:     options.Log.With("agent", options.Agent.String(), "pid", command.Process.Pid, "version", options.Version),
		output:  output,
		reader:  bufio.NewReaderSize(output, 64<<10),
		input:   input,
		reason:  stopNone,
		exited:  make(chan struct{}),
	}
	p.log.Info("agent_process_started")
	go p.wait()
	return p, nil
}

func (p *Process) wait() {
	_ = p.command.Wait()
	// A command that the agent started can still run in the process group. No
	// session owns it now, so end it. Agents start their shared services in
	// other groups. A free group ID gives an error, which has no effect.
	_ = procgroup.Signal(p.command.Process, syscall.SIGKILL)
	p.reasonMu.Lock()
	reason := p.reason
	p.reasonMu.Unlock()
	p.log.Info("agent_process_ended", "reason", string(reason), "exit_code", p.command.ProcessState.ExitCode())
	close(p.exited)
	time.AfterFunc(drainTimeout, func() { _ = p.output.Close() })
}

// Exited is closed when the process ended.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// WriteJSON writes one line.
func (p *Process) WriteJSON(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return p.writeLine(line)
}

// writeLine kills the process when the write takes too long. A deadline of the
// pipe is not sufficient, because Windows pipes have none, and the process
// cannot continue after a part of a line.
func (p *Process) writeLine(line []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	timer := time.AfterFunc(writeTimeout, func() { p.Kill(StopInputBlocked) })
	defer timer.Stop()
	_, err := p.input.Write(append(line, '\n'))
	return err
}

// ReadLine returns the next line without its line feed. Only one goroutine
// may read. Empty lines are skipped.
func (p *Process) ReadLine() ([]byte, error) {
	for {
		var line []byte
		for {
			part, err := p.reader.ReadSlice('\n')
			line = append(line, part...)
			if len(line) > maximumLine {
				return nil, errLineTooLong
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil {
				return nil, err
			}
			break
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			return line, nil
		}
	}
}

// CloseInput closes stdin. The agent then exits on its own.
func (p *Process) CloseInput() {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_ = p.input.Close()
}

// Stop closes stdin and waits for the end of the process. After StopTimeout it
// kills the process and its children.
func (p *Process) Stop(reason StopReason) {
	p.setReason(reason)
	// A blocked write holds the lock of CloseInput until its limit, so close
	// the file directly. That also ends the write.
	_ = p.input.Close()
	timer := time.NewTimer(StopTimeout)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
		p.kill()
	}
}

// Kill ends the process and its children without a grace period.
func (p *Process) Kill(reason StopReason) {
	p.setReason(reason)
	p.kill()
}

func (p *Process) kill() {
	select {
	case <-p.exited:
		// Another process can have the ID now.
		return
	default:
	}
	killTree(p.command.Process)
	<-p.exited
}

func (p *Process) setReason(reason StopReason) {
	p.reasonMu.Lock()
	defer p.reasonMu.Unlock()
	if p.reason == stopNone {
		p.reason = reason
	}
}

func killTree(process *os.Process) {
	if runtime.GOOS == "windows" {
		// procgroup reaches only the leader on Windows. taskkill also ends its
		// children, for example the program that an npm `.cmd` file started.
		if exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(process.Pid)).Run() == nil {
			return
		}
	}
	if err := procgroup.Signal(process, syscall.SIGKILL); err != nil {
		_ = process.Kill()
	}
}

// outputTimeout limits a command that only reads a state.
const outputTimeout = 20 * time.Second

// Output runs a short command of an agent and returns its stdout. The exit
// code is -1 when the command did not run to its end.
func Output(ctx context.Context, path string, arguments ...string) (output string, exitCode int, err error) {
	ctx, cancel := context.WithTimeout(ctx, outputTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = environment(path, nil)
	procgroup.Set(command)
	command.Cancel = func() error { killTree(command.Process); return nil }
	command.WaitDelay = drainTimeout
	var buffer bytes.Buffer
	command.Stdout = &buffer
	err = command.Run()
	if command.ProcessState == nil {
		return "", -1, err
	}
	return buffer.String(), command.ProcessState.ExitCode(), err
}

// Follow runs a command that talks to the user, such as a vendor login, and
// calls line for each line of its stdout and stderr without terminal escape
// sequences. It returns after the command ended. When ctx ends, it kills the
// command and its children.
func Follow(ctx context.Context, path string, arguments []string, line func(string)) error {
	reader, writer := io.Pipe()
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = environment(path, []string{"NO_COLOR=1"})
	procgroup.Set(command)
	command.Cancel = func() error { killTree(command.Process); return nil }
	command.WaitDelay = drainTimeout
	// One writer for both streams, so exec copies them with one goroutine.
	command.Stdout, command.Stderr = writer, writer
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			line(escapePattern.ReplaceAllString(scanner.Text(), ""))
		}
		// A line above the scanner limit must not block the command.
		_, _ = io.Copy(io.Discard, reader)
	}()
	err := command.Run()
	_ = writer.Close()
	<-done
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
