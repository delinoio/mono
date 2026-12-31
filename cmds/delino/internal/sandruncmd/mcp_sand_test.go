// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSandMCPSelection(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	for _, service := range []string{"all", "ownsand", "sandcrew", "sandflow", "sandrun", "gateway"} {
		t.Run(service, func(t *testing.T) {
			f := newFixture(t)
			flags := []string{"--service", service}
			if service == "all" {
				f.env["SANDCREW_ORG"] = f.org
				f.env["OWNSAND_ORG"] = f.org
			} else if service != "gateway" {
				if r := f.runMCP("", "mcp", "--service", service); r.code != ExitUsage {
					t.Fatal(r)
				}
				flags = append(flags, "--org", f.org)
			}
			ctx, cs, _ := startMCPWithFlags(t, f, flags...)
			r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]string{"code": "() => tools.map(t => t.name)"}})
			if err != nil || r.IsError {
				t.Fatal(err, r)
			}
			got := mcpResultText(r)
			for svc, name := range map[string]string{"gateway": "gateway_overview", "sandrun": "list_sessions", "ownsand": "ownsand_list_devices", "sandcrew": "sandcrew_list_sessions", "sandflow": "sandflow_submit_program"} {
				want := service == svc || service == "all" && svc != "sandrun" && svc != "sandflow"
				if strings.Contains(got, `"`+name+`"`) != want {
					t.Fatalf("service %s, %s visibility: %s", service, name, got)
				}
			}
			if service == "sandcrew" {
				if text := mcpCommandToolError(t, ctx, cs, "sandcrew_list_sessions", map[string]any{}); !strings.Contains(text, "delino login") {
					t.Error(text)
				}
				mcpCommandToolError(t, ctx, cs, "ownsand_list_devices", map[string]any{})
			}
		})
	}
}

func TestSandMCPInstall(t *testing.T) {
	for _, svc := range []string{"ownsand", "sandcrew", "sandflow"} {
		t.Run(svc, func(t *testing.T) {
			f := newFixture(t)
			origin := "--" + svc + "-api-url"
			args := []string{"mcp", "install", "codex", "--service", svc, "--org", f.org, origin}
			if r := f.runMCP("", append(args, "https://user:private@invalid.example")...); r.code != ExitUsage || strings.Contains(r.stdout+r.stderr, "private") {
				t.Fatal(r)
			}
			if runtime.GOOS == "windows" {
				return
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CODEX_HOME", "")
			t.Setenv("XDG_CONFIG_HOME", "")
			f.env[strings.ToUpper(svc)+"_API_KEY"] = "private-key"
			if r := f.runMCP("", append(args, "https://api.example")...); r.code != ExitOK {
				t.Fatal(r)
			}
			b, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			for _, flag := range []string{"--service", svc, origin, f.org, "https://api.example"} {
				if !strings.Contains(string(b), flag) {
					t.Errorf("missing %s", flag)
				}
			}
			if strings.Contains(string(b), "private-key") {
				t.Error("installed secret")
			}
		})
	}
}
