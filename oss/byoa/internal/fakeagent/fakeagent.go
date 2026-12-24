// SPDX-License-Identifier: Apache-2.0

// Package fakeagent lets a test binary act as an agent program, so that the
// driver tests need no installed agent.
package fakeagent

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

const variable = "BYOA_FAKE_AGENT"

// Main runs the program that the environment names and exits. Without one, it
// runs the tests. Call it from TestMain.
func Main(m *testing.M, programs map[string]func(arguments []string)) {
	if program := programs[os.Getenv(variable)]; program != nil {
		program(os.Args[1:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Use makes processes that the test starts run the named program, and returns
// the path of the executable. Tests that use it cannot run in parallel.
func Use(t *testing.T, program string) string {
	t.Helper()
	t.Setenv(variable, program)
	// The race detector waits one second at the end of each process.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// Install puts the test binary with another name in a directory.
func Install(t *testing.T, directory, name string) string {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(directory, name)
	if err := os.Link(source, path); err == nil {
		return path
	}
	input, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(output, input); err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// Log discards the log of a driver.
func Log() *slog.Logger { return slog.New(slog.DiscardHandler) }

// Message is one line of JSON.
type Message = map[string]any

// Stream reads and writes the lines of an agent.
type Stream struct{ input *bufio.Reader }

// NewStream uses stdin and stdout.
func NewStream() *Stream { return &Stream{input: bufio.NewReader(os.Stdin)} }

// Read returns the next message, or nil after the end of the input.
func (s *Stream) Read() Message {
	line, err := s.input.ReadBytes('\n')
	if err != nil {
		return nil
	}
	var message Message
	if json.Unmarshal(line, &message) != nil {
		os.Exit(3)
	}
	return message
}

// Write sends messages.
func (s *Stream) Write(messages ...Message) {
	for _, message := range messages {
		line, err := json.Marshal(message)
		if err != nil {
			os.Exit(4)
		}
		if _, err := os.Stdout.Write(append(line, '\n')); err != nil {
			os.Exit(5)
		}
	}
}

// Child starts a process that ends only when it is killed, so that a test can
// check that byoa also ends the children of an agent.
func Child() *exec.Cmd {
	path, _ := os.Executable()
	command := exec.Command(path)
	command.Env = append(os.Environ(), variable+"=child")
	return command
}
