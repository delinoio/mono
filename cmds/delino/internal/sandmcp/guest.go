// SPDX-License-Identifier: Apache-2.0

package sandmcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/uuidv7"
)

// Leave room for JSON escaping (up to six bytes per byte) and metadata
// inside Code Mode's 1 MiB operation result limit.
const maxPreview = 128 << 10

type execInput struct {
	ID      string            `json:"sandbox_id"`
	Command []string          `json:"command"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Wait    *int              `json:"wait_seconds,omitempty" jsonschema:"0 to 50, default 50. Zero detaches on start."`
	Timeout int64             `json:"timeout_seconds,omitempty" jsonschema:"guest timeout, default no timeout"`
	Limit   *int              `json:"max_output_bytes,omitempty" jsonschema:"combined stdout and stderr limit, 0 to 131072"`
}

type execOutput struct {
	ID           string `json:"exec_id"`
	Running      bool   `json:"running"`
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	Truncated    bool   `json:"truncated"`
	ExitCode     *int64 `json:"exit_code,omitempty"`
	Signal       *int32 `json:"signal,omitempty"`
	TimedOut     bool   `json:"timed_out"`
	Failure      string `json:"failure_reason,omitempty"`
	SandboxEnded string `json:"sandbox_ended,omitempty"`
}

type readInput struct {
	ID   string `json:"sandbox_id"`
	Path string `json:"path"`
}

type readOutput struct {
	Text   *string `json:"text,omitempty"`
	Base64 string  `json:"data_base64,omitempty"`
}

type writeInput struct {
	ID     string  `json:"sandbox_id"`
	Path   string  `json:"path"`
	Text   *string `json:"text,omitempty"`
	Base64 *string `json:"data_base64,omitempty"`
	Mode   uint32  `json:"mode,omitempty"`
}

type writeOutput struct {
	Size int64 `json:"size_bytes"`
}

func guest[I, O any](s *mcp.Server, client ownClient, name, description string, id func(I) string, fn func(context.Context, *ownsand.Sandbox, I) (O, error)) {
	add(s, &mcp.Tool{Name: "ownsand_" + name, Description: description}, func(ctx context.Context, in I) (O, error) {
		var zero O
		c, err := client(ctx)
		if err != nil {
			return zero, err
		}
		sb, err := c.Sandbox("", id(in))
		if err != nil {
			return zero, err
		}
		defer sb.Close()
		return fn(ctx, sb, in)
	})
}

func registerGuest(s *mcp.Server, client ownClient) {
	guest(s, client, "exec", "Execute an argument array. A wait timeout detaches without stopping the command.", func(in execInput) string { return in.ID }, exec)
	guest(s, client, "read_file", "Read an absolute guest path up to 128 KiB as UTF-8 or base64.", func(in readInput) string { return in.ID }, readFile)
	guest(s, client, "write_file", "Write text or data_base64 to an absolute guest path.", func(in writeInput) string { return in.ID }, writeFile)
}

func exec(ctx context.Context, sb *ownsand.Sandbox, in execInput) (execOutput, error) {
	var out execOutput
	wait, remaining := 50, maxPreview
	if in.Wait != nil {
		wait = *in.Wait
	}
	if in.Limit != nil {
		remaining = *in.Limit
	}
	if wait < 0 || wait > 50 {
		return out, invalidInput("wait_seconds must be between 0 and 50")
	}
	if in.Timeout < 0 || in.Timeout > (1<<63-1)/int64(time.Second) {
		return out, invalidInput("invalid timeout_seconds")
	}
	if remaining < 0 || remaining > maxPreview {
		return out, invalidInput("max_output_bytes must be between 0 and 131072")
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return out, err
	}
	out.ID = id
	var stdout, stderr bytes.Buffer
	started := false
	// At zero wait only wait for confirmation. Never report running for an
	// unconfirmed request, whose delivery is uncertain.
	run, cancel := context.WithTimeout(ctx, time.Duration(max(1, wait))*time.Second)
	defer cancel()
	res, err := sb.Exec(run, ownsand.ExecParams{ExecID: id, Command: in.Command, WorkingDirectory: in.Cwd, Env: in.Env, Timeout: time.Duration(in.Timeout) * time.Second, OnEvent: func(e ownsand.ExecEvent) error {
		switch e.Kind {
		case ownsand.ExecEventStarted:
			started = true
			if wait == 0 {
				cancel()
			}
		case ownsand.ExecEventOutputTruncated:
			out.Truncated = true
		case ownsand.ExecEventStdout, ownsand.ExecEventStderr:
			started = true
			buf := &stdout
			if e.Kind == ownsand.ExecEventStderr {
				buf = &stderr
			}
			n := min(len(e.Data), remaining)
			buf.Write(e.Data[:n])
			remaining -= n
			if n < len(e.Data) {
				out.Truncated = true
			}
		}
		return nil
	}})
	out.Stdout, out.Stderr = stdout.String(), stderr.String()
	if err != nil {
		if run.Err() != nil && !errors.Is(ctx.Err(), context.Canceled) {
			if !started {
				return out, fmt.Errorf("exec %s was not confirmed before the deadline", id)
			}
			out.Running = true
			return out, nil
		}
		return out, err
	}
	out.ExitCode, out.Signal, out.TimedOut = res.ExitCode, res.Signal, res.TimedOut
	out.Truncated = out.Truncated || res.Incomplete
	if res.Kind == ownsand.ExecResultFailed {
		out.Failure = res.FailureReason.String()
	}
	if res.Kind == ownsand.ExecResultSandboxEnded {
		out.SandboxEnded = res.EndReason.String()
	}
	return out, nil
}

type fileBuffer struct{ bytes.Buffer }

func (b *fileBuffer) Write(p []byte) (int, error) {
	if len(p) > maxPreview-b.Len() {
		return 0, errors.New("file exceeds 128 KiB")
	}
	return b.Buffer.Write(p)
}

func readFile(ctx context.Context, sb *ownsand.Sandbox, in readInput) (readOutput, error) {
	var b fileBuffer
	if _, err := sb.ReadFile(ctx, in.Path, &b); err != nil {
		return readOutput{}, err
	}
	if !utf8.Valid(b.Bytes()) {
		return readOutput{Base64: base64.StdEncoding.EncodeToString(b.Bytes())}, nil
	}
	text := b.String()
	return readOutput{Text: &text}, nil
}

func writeFile(ctx context.Context, sb *ownsand.Sandbox, in writeInput) (writeOutput, error) {
	if (in.Text == nil) == (in.Base64 == nil) {
		return writeOutput{}, invalidInput("supply exactly one of text and data_base64")
	}
	var data []byte
	if in.Text != nil {
		data = []byte(*in.Text)
	} else {
		var err error
		data, err = base64.StdEncoding.DecodeString(*in.Base64)
		if err != nil {
			return writeOutput{}, invalidInput("invalid data_base64")
		}
	}
	n, err := sb.WriteFile(ctx, in.Path, bytes.NewReader(data), ownsand.WriteOptions{Mode: in.Mode})
	return writeOutput{Size: n}, err
}
