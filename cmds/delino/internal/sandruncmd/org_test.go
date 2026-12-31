// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type organizationListFixture struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
	organizations []*sandrunv1.Organization
}

func (f organizationListFixture) ListOrganizations(context.Context, *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{Organizations: f.organizations}), nil
}

func TestOrgListMarksSelectedUUIDRegardlessOfCase(t *testing.T) {
	t.Parallel()
	const selected = "019abcde-1234-7abc-8def-012345abcdef"
	const other = "019abcde-1234-7abc-8def-012345abcdea"
	f := newFixture(t)
	_, handler := sandrunv1connect.NewOrganizationServiceHandler(organizationListFixture{
		organizations: []*sandrunv1.Organization{{OrganizationId: selected}, {OrganizationId: other}},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()
	jsonList := f.ok("", "--output", "json", "org", "list").stdout

	for _, source := range []string{"flag", "environment", "settings"} {
		for _, spelling := range []struct{ name, id string }{
			{"lowercase", selected},
			{"uppercase", strings.ToUpper(selected)},
			{"mixed-case", "019aBCde-1234-7aBc-8DeF-012345abcdef"},
		} {
			t.Run(source+"/"+spelling.name, func(t *testing.T) {
				f := *f
				f.t = t
				args := []string{"org", "list"}
				saved := other
				delete(f.env, EnvOrganization)
				switch source {
				case "flag":
					args = append(args, "--org", spelling.id)
					f.env[EnvOrganization] = other
				case "environment":
					f.env[EnvOrganization] = spelling.id
				case "settings":
					saved = spelling.id
				}
				config := []byte(`{"organization_id":"` + saved + `"}`)
				if err := os.WriteFile(filepath.Join(f.cfg, configFile), config, 0o600); err != nil {
					t.Fatal(err)
				}

				out := f.ok("", args...).stdout
				var marked []string
				for line := range strings.SplitSeq(out, "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && fields[0] == "*" {
						marked = append(marked, fields[1])
					}
				}
				if !slices.Equal(marked, []string{selected}) || !strings.Contains(out, other) {
					t.Fatalf("want only %s marked with %s listed, got:\n%s", selected, other, out)
				}
				if got := f.ok("", append(args, "--output", "json")...).stdout; got != jsonList {
					t.Fatalf("selection changed JSON output: got %q, want %q", got, jsonList)
				}
			})
		}
	}
}

// U+2801 has no emoji variation sequence, so U+FE0F does not widen it and the
// role column starts at the same display cell in every row. JSON keeps the
// original names.
func TestOrgListAlignsNonEmojiBaseWithPresentationSelector(t *testing.T) {
	t.Parallel()
	names := []string{"AAAAAA", "\u2801", "\u2801\ufe0f", "\u2708\ufe0f"}
	orgs := make([]*sandrunv1.Organization, len(names))
	for i, name := range names {
		orgs[i] = &sandrunv1.Organization{
			OrganizationId: "019abcde-1234-7abc-8def-012345abcde" + string(rune('0'+i)),
			Name:           name,
			CallerRole:     sandrunv1.Role_ROLE_OWNER,
		}
	}
	f := newFixture(t)
	_, handler := sandrunv1connect.NewOrganizationServiceHandler(organizationListFixture{organizations: orgs})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	// Cells that a terminal draws for each name: it ignores U+FE0F after
	// U+2801 and draws U+2708 with U+FE0F as a wide emoji.
	cells := []int{6, 1, 1, 2}
	rows := strings.Split(strings.TrimSuffix(f.ok("", "org", "list").stdout, "\n"), "\n")[1:]
	if len(rows) != len(names) {
		t.Fatalf("got %d rows, want %d", len(rows), len(names))
	}
	for i, row := range rows {
		_, after, ok := strings.Cut(row, names[i])
		if !ok {
			t.Fatalf("row %d = %q does not contain the name %q", i, row, names[i])
		}
		// The name column is 6 cells wide and the gap is 2 spaces.
		if want := 6 - cells[i] + 2; len(after)-len(strings.TrimLeft(after, " ")) != want {
			t.Fatalf("row %d = %q: %d spaces after the name, want %d", i, row, len(after)-len(strings.TrimLeft(after, " ")), want)
		}
	}
	var decoded struct {
		Organizations []struct {
			Name string `json:"name"`
		} `json:"organizations"`
	}
	if err := json.Unmarshal([]byte(f.ok("", "--output", "json", "org", "list").stdout), &decoded); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, o := range decoded.Organizations {
		got = append(got, o.Name)
	}
	if !slices.Equal(got, names) {
		t.Fatalf("JSON names = %q, want %q", got, names)
	}
}

// 'org use' writes config.json through a synced atomic replace: the file is
// private on Linux and macOS and no temporary file stays in the directory.
func TestOrgUseWritesPrivateSettingsWithoutLeftovers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ok("", "org", "use", f.org)
	path := filepath.Join(f.cfg, configFile)
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), f.org) {
		t.Fatalf("settings file = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("settings mode = %v, want 0600", got)
		}
	}
	entries, err := os.ReadDir(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}

// An empty organization ID is a usage error in both credential modes. It must
// not reach the lookup or rewrite config.json; a nonempty ID still saves.
func TestOrgUseRejectsEmptyID(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"logto", "api-key"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			if mode == "api-key" {
				f.env[EnvAPIKey] = f.srv.APIKey
			}
			path := filepath.Join(f.cfg, configFile)
			seed := []byte("{\"organization_id\":\"seeded-org\"}\n")
			if err := os.WriteFile(path, seed, 0o600); err != nil {
				t.Fatal(err)
			}
			r := f.run("", "org", "use", "")
			if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "organization-id") {
				t.Fatalf("org use \"\" = %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, seed) {
				t.Fatalf("config.json = %q, %v; want unchanged %q", got, err, seed)
			}
			f.ok("", "org", "use", f.org)
			if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), f.org) {
				t.Fatalf("config.json after nonempty use = %q, %v", got, err)
			}
		})
	}
}

func TestOrgUseAndSettings(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := f.srv.AddOrganization("other").GetOrganizationId()
	seedLink(t, f, f.org)
	seedLink(t, f, other)
	f.ok("", "org", "use", f.org)
	r := f.ok("", "org", "list")
	if !strings.Contains(r.stdout, "* ") && !strings.Contains(r.stdout, "*  ") {
		t.Fatalf("selected organization not marked: %s", r.stdout)
	}
	f.ok("", "org-settings", "get")
	if r := f.run("", "org", "use", "missing"); r.code != ExitError {
		t.Fatalf("org use of an unknown organization = %d", r.code)
	}
	r = f.ok("", "--output", "json", "org-settings", "get")
	if strings.TrimSpace(r.stdout) != "{}" {
		t.Fatalf("settings = %s", r.stdout)
	}
	f.ok("", "org-settings", "set-dev-session-limit", "2")
	r = f.ok("", "org-settings", "get")
	if !strings.Contains(r.stdout, "max_dev_sessions_per_user: 2") {
		t.Fatalf("settings = %s", r.stdout)
	}
	f.ok("", "org-settings", "clear-dev-session-limit")
	if r := f.ok("", "org-settings", "get"); !strings.Contains(r.stdout, "none") {
		t.Fatalf("cleared settings = %s", r.stdout)
	}
	if r := f.run("", "org-settings", "set-dev-session-limit", "0"); r.code != ExitUsage {
		t.Fatalf("limit 0 = %d", r.code)
	}
	// SANDRUN_ORG and --org override the stored organization.
	f.env[EnvOrganization] = other
	r = f.ok("", "--output", "json", "ownsand", "show")
	if !strings.Contains(r.stdout, other) {
		t.Fatalf("SANDRUN_ORG not used: %s", r.stdout)
	}
	r = f.ok("", "--org", f.org, "--output", "json", "ownsand", "show")
	if !strings.Contains(r.stdout, f.org) {
		t.Fatalf("--org not used: %s", r.stdout)
	}
}

// The 'org use' confirmation names the saved default and, when SANDRUN_ORG
// selects another organization, the one that unflagged commands really use.
func TestOrgUseReportsActiveOverride(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := f.srv.AddOrganization("other").GetOrganizationId()
	seedLink(t, f, f.org)
	seedLink(t, f, other)
	saved := func(id string) string {
		return "Saved the organization " + id + " as the default.\n"
	}
	assertNextCommandUses := func(want, unwanted string) {
		t.Helper()
		out := f.ok("", "--output", "json", "ownsand", "show").stdout
		if !strings.Contains(out, want) || strings.Contains(out, unwanted) {
			t.Fatalf("unflagged command must use %s, got: %s", want, out)
		}
	}
	assertSaved := func(id string) {
		t.Helper()
		if got := savedOrganization(t, f); got != id {
			t.Fatalf("saved organization = %q, want %q", got, id)
		}
	}

	f.env[EnvOrganization] = f.org
	r := f.ok("", "org", "use", other)
	want := saved(other) + "SANDRUN_ORG is set, so commands without --org use the organization " + f.org + ".\n"
	if r.stderr != want || r.stdout != "" {
		t.Fatalf("stdout %q, stderr %q; want stderr %q", r.stdout, r.stderr, want)
	}
	assertSaved(other)
	assertNextCommandUses(f.org, other)

	// The same organization in another letter case is not a different one.
	f.env[EnvOrganization] = strings.ToUpper(other)
	if r := f.ok("", "org", "use", other); r.stderr != saved(other) {
		t.Fatalf("stderr with matching override = %q", r.stderr)
	}

	delete(f.env, EnvOrganization)
	assertNextCommandUses(other, f.org)
	if r := f.ok("", "org", "use", f.org); r.stderr != saved(f.org) {
		t.Fatalf("stderr without override = %q", r.stderr)
	}
	assertSaved(f.org)
	assertNextCommandUses(f.org, other)
}

type organizationGetFixture struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
	organization *sandrunv1.Organization
}

func (f organizationGetFixture) GetOrganization(context.Context, *connect.Request[sandrunv1.GetOrganizationRequest]) (*connect.Response[sandrunv1.GetOrganizationResponse], error) {
	return connect.NewResponse(&sandrunv1.GetOrganizationResponse{Organization: f.organization}), nil
}

func TestOrgSettingsGetOmittedFields(t *testing.T) {
	t.Parallel()
	limit := int32(3)
	for _, tc := range []struct {
		name       string
		org        *sandrunv1.Organization
		wantCode   int
		wantText   string
		wantJSON   string
		wantStderr bool
	}{
		{name: "settings omitted", org: &sandrunv1.Organization{OrganizationId: "o"}, wantText: "max_dev_sessions_per_user: none\n", wantJSON: "{}"},
		{name: "organization omitted", wantCode: ExitError, wantStderr: true},
		{
			name:     "limit present",
			org:      &sandrunv1.Organization{OrganizationId: "o", Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: &limit}},
			wantText: "max_dev_sessions_per_user: 3\n",
			wantJSON: `{"max_dev_sessions_per_user":3}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, handler := sandrunv1connect.NewOrganizationServiceHandler(organizationGetFixture{organization: tc.org})
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			f.env[EnvOrganization] = f.org
			f.env[EnvAPIURL] = srv.URL
			f.httpClient = srv.Client()
			for _, format := range []string{"text", "json"} {
				args := []string{"org-settings", "get"}
				want := tc.wantText
				if format == "json" {
					args = append([]string{"--output", "json"}, args...)
					want = tc.wantJSON
					if want != "" {
						want += "\n"
					}
				}
				r := f.run("", args...)
				if r.code != tc.wantCode {
					t.Fatalf("%s: exit = %d, want %d: %s%s", format, r.code, tc.wantCode, r.stdout, r.stderr)
				}
				if tc.wantCode != 0 {
					want = ""
				}
				if r.stdout != want {
					t.Errorf("%s: stdout = %q, want %q", format, r.stdout, want)
				}
				if tc.wantStderr && r.stderr == "" {
					t.Errorf("%s: want an error on stderr", format)
				}
			}
		})
	}
}

// An explicitly empty --org is a usage error, even when SANDRUN_ORG and a
// saved organization exist, and it sends no request. An omitted --org still
// uses the environment, and a nonempty --org wins over it.
func TestEmptyOrgOverrideIsUsageError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.cfg, configFile), []byte("{\"organization_id\":\"saved-org\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env[EnvOrganization] = "env-org"
	tr := &countingTransport{}
	f.httpClient = &http.Client{Transport: tr}
	for _, args := range [][]string{
		{"session", "list", "--org="},
		{"--org=", "session", "list"},
		{"--org", "", "session", "list"},
		{"profile", "list", "--org="},
		{"mcp", "--org="},
	} {
		run := f.run
		if args[0] == "mcp" {
			run = f.runMCP
		}
		r := run("", args...)
		if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "--org requires a nonempty organization ID") {
			t.Errorf("sandrun %v = %d, stdout %q, stderr %q; want usage error", args, r.code, r.stdout, r.stderr)
		}
	}
	tr.assertNoRequests(t)

	// Control: omitted and nonempty overrides still reach the API.
	f.httpClient = nil
	f.env[EnvOrganization] = f.org
	f.ok("", "session", "list")
	f.env[EnvOrganization] = "env-org"
	f.ok("", "session", "list", "--org", f.org)
}
