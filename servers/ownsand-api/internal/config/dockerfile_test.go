// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

const runtimeSTUNAddr = "0.0.0.0:3478"

func TestRuntimeImageSTUNAddr(t *testing.T) {
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtimeStageSTUNAddr(string(dockerfile))
	if err != nil {
		t.Fatal(err)
	}
	// A loopback listener cannot receive datagrams from a published UDP port.
	if got != runtimeSTUNAddr {
		t.Errorf("Dockerfile final stage sets %s to %q, want %q", EnvSTUNAddr, got, runtimeSTUNAddr)
	}
}

func TestRuntimeStageSTUNAddr(t *testing.T) {
	for _, tc := range []struct {
		name       string
		dockerfile string
		want       string
	}{
		{"late loopback override", "FROM scratch\nENV STUN_ADDR=0.0.0.0:3478\nENV STUN_ADDR=127.0.0.1:3478", "127.0.0.1:3478"},
		{"wildcard in unrelated stage", "FROM scratch AS build\nENV STUN_ADDR=0.0.0.0:3478\nFROM scratch", ""},
		{"double quotes", "FROM scratch\nENV STUN_ADDR=\"0.0.0.0:3478\"", runtimeSTUNAddr},
		{"single quotes and legacy syntax", "FROM scratch\nENV STUN_ADDR '0.0.0.0:3478'", runtimeSTUNAddr},
		{"continued assignments with CRLF", "from scratch\r\nenv OTHER=\"a b\" \\\r\n  STUN_ADDR=0.0.0.0:3478 OTHER=value\r\n", runtimeSTUNAddr},
		{"last assignment on same line", "FROM scratch\nENV STUN_ADDR=0.0.0.0:3478 STUN_ADDR=127.0.0.1:3478", "127.0.0.1:3478"},
		{"continuation in another instruction", "FROM scratch\nENV STUN_ADDR=127.0.0.1:3478\nRUN echo \\\nENV STUN_ADDR=0.0.0.0:3478", "127.0.0.1:3478"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runtimeStageSTUNAddr(tc.dockerfile)
			if err != nil || got != tc.want {
				t.Fatalf("runtimeStageSTUNAddr = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

var (
	dockerfileEnvAssignment = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)=("[^"\\]*"|'[^']*'|[^ \t"'\\]*)([ \t]+|$)`)
	dockerfileLegacyEnv     = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)[ \t]+(.+)$`)
)

// runtimeStageSTUNAddr requires a literal ENV assignment in the final stage.
// It supports the default Dockerfile escape character and the common literal
// ENV forms. If the Dockerfile needs expansion, inherited values, or heredocs,
// use an image inspection check for this contract.
func runtimeStageSTUNAddr(dockerfile string) (string, error) {
	var finalEnv []string
	var instruction strings.Builder
	for _, line := range strings.Split(dockerfile, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if comment, ok := strings.CutPrefix(trimmed, "#"); ok {
			name, value, directive := strings.Cut(comment, "=")
			if directive && strings.EqualFold(strings.TrimSpace(name), "escape") && strings.TrimSpace(value) != "\\" {
				return "", fmt.Errorf("unsupported Dockerfile escape directive %q", trimmed)
			}
			continue
		}
		line = strings.TrimRight(line, " \t\r")
		if fragment, continued := strings.CutSuffix(line, "\\"); continued && !strings.HasSuffix(fragment, "\\") {
			instruction.WriteString(fragment)
			continue
		}
		instruction.WriteString(line)
		text := strings.TrimSpace(instruction.String())
		instruction.Reset()
		end := strings.IndexAny(text, " \t")
		if end < 0 {
			continue
		}
		args := strings.TrimSpace(text[end:])
		switch strings.ToUpper(text[:end]) {
		case "FROM":
			finalEnv = nil
		case "ENV":
			finalEnv = append(finalEnv, args)
		case "ADD", "COPY", "RUN":
			if strings.Contains(args, "<<") {
				return "", fmt.Errorf("unsupported Dockerfile heredoc in %q", text)
			}
		}
	}
	if instruction.Len() != 0 {
		return "", fmt.Errorf("unfinished Dockerfile instruction")
	}

	var addr string
	for _, args := range finalEnv {
		if legacy := dockerfileLegacyEnv.FindStringSubmatch(args); legacy != nil {
			if legacy[1] == EnvSTUNAddr {
				addr = unquoteDockerfileEnv(legacy[2])
			}
			continue
		}
		for args != "" {
			assignment := dockerfileEnvAssignment.FindStringSubmatch(args)
			if assignment == nil {
				return "", fmt.Errorf("unsupported final-stage Dockerfile ENV syntax in %q", args)
			}
			if assignment[1] == EnvSTUNAddr {
				addr = unquoteDockerfileEnv(assignment[2])
			}
			args = args[len(assignment[0]):]
		}
	}
	return addr, nil
}

func unquoteDockerfileEnv(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}
