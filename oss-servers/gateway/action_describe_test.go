// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/google/jsonschema-go/jsonschema"
)

// describeState holds one real object for each reference of an input.
type describeState struct {
	g     *gateway
	s     *state
	owner identity.Session
	team  string
	keyID string
	runID string
}

func newDescribeState(t *testing.T) describeState {
	t.Helper()
	t.Setenv("DELIVERY_TOKEN", "fixture")
	t.Setenv("WEBHOOKS", "[]")
	f := describeState{g: &gateway{key: make([]byte, 32)}, s: &state{}}
	now := time.Now()
	var err error
	if f.owner, err = f.s.Identity.Bootstrap("owner@example.test", "local fixture password", now); err != nil {
		t.Fatal(err)
	}
	ws := f.owner.Workspace
	f.team = f.s.Identity.Workspaces[ws].Team
	binding := func(ref, purpose, origin string) map[string]string {
		return map[string]string{"Workspace": ws, "Ref": ref, "Purpose": purpose, "Origin": origin, "Backend": "vault", "Endpoint": "https://vault.example.test", "Mount": "kv", "Secret": "s", "Field": "value", "TokenEnv": "DELIVERY_TOKEN"}
	}
	stores, _ := json.Marshal([]map[string]string{
		binding("delivery", "delivery", ""),
		binding("elsewhere", "provider", "https://other.example.test"),
	})
	t.Setenv("SECRET_STORES", string(stores))
	f.keyID = f.must(t, "key.issue", `{}`).(keys.Issued).KeyID
	f.runID = f.must(t, "run.start", `{"KeyID":"`+f.keyID+`"}`).(*keys.Run).ID
	f.must(t, "provider.set", `{"Name":"mock","Mock":true}`)
	f.must(t, "provider.set", `{"Name":"real","BaseURL":"https://real.example.test","RequiresKey":true}`)
	f.must(t, "credential.set", `{"Name":"cred","Provider":"real","Secret":"fixture"}`)
	f.must(t, "alias.set", `{"Name":"chat","Routes":[{"Provider":"real","Key":"cred","Model":"m"}]}`)
	return f
}

// call runs a handler as Execute does after the grant checks.
func (f describeState) call(t *testing.T, action, input string) (any, error) {
	t.Helper()
	raw := json.RawMessage(input)
	var out any
	var err error
	switch action {
	case "playground", "model.sync":
		out, err = f.g.operation(t.Context(), f.owner.Actor, f.owner.Workspace, action, raw)
	case "oidc.login", "oidc.link":
		err = decode(raw, &tokenInput{})
	default:
		out, err = f.g.dispatchManagement(f.s, f.owner.Actor, f.owner.Workspace, action, raw, preparation{}, time.Now())
	}
	return out, explain(action, raw, err)
}

func (f describeState) must(t *testing.T, action, input string) any {
	t.Helper()
	out, err := f.call(t, action, input)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return out
}

func resolveSchema(t *testing.T, document any) *jsonschema.Resolved {
	t.Helper()
	b, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// Each management action needs one correct entry in actionDocs.
func TestActionRegistry(t *testing.T) {
	t.Parallel()
	for name := range actionDocs {
		if commands[name] == 0 {
			t.Errorf("%s is not an action of management.proto", name)
		}
	}
	var descriptions string
	for name := range commands {
		t.Run(name, func(t *testing.T) {
			d, ok := actionDocs[name]
			if !ok {
				t.Fatal("add an entry to actionDocs")
			}
			if d.Description == "" || d.ReadOnly && d.Destructive {
				t.Error("add a description, and do not combine ReadOnly and Destructive")
			}
			object := d.object()
			info := (&gateway{}).actionInfo(name)
			properties := info.InputSchema["properties"].(map[string]any)
			if d.Fields != nil && len(d.Fields) != len(properties) {
				t.Errorf("Fields must name fields of %s", object.Type)
			}
			for _, field := range slices.Concat(d.Required, d.Secrets) {
				if properties[field] == nil {
					t.Errorf("the input has no field %s", field)
				}
			}
			for field := range properties {
				secret := slices.Contains([]string{"Secret", "Password", "Token"}, field)
				if secret != slices.Contains(d.Secrets, field) {
					t.Errorf("list the secret field %s in Secrets", field)
				}
			}
			if (d.Input == nil) != (len(properties) == 0) || d.Input != nil && d.Example == "" {
				t.Error("an action with an input needs fields and an example")
			}
			var example any
			if err := json.Unmarshal(info.Example, &example); err != nil {
				t.Fatal(err)
			}
			if err := resolveSchema(t, info.InputSchema).Validate(example); err != nil {
				t.Errorf("example: %v", err)
			}
			if err := inputNotes.Check(info.Example, object, errInvalid); err != nil {
				t.Errorf("example: %+v", err)
			}
			b, _ := json.Marshal(info)
			descriptions += string(b)
		})
	}
	for name, help := range inputNotes.Help {
		quoted, _ := json.Marshal(help)
		if !strings.Contains(descriptions, `"description":`+string(quoted)) {
			t.Errorf("no input uses the help for %s", name)
		}
	}
	for typ, required := range inputNotes.Required {
		known := inputNotes.JSON(schema.Object{Type: typ})["properties"].(map[string]any)
		for _, field := range required {
			if known[field] == nil {
				t.Errorf("%s has no field %s", typ, field)
			}
		}
	}
}

// A handler that decodes a different type would ignore a published field, or
// reject it as unknown. A value of the wrong type proves that it reads the field.
func TestHandlersDecodePublishedFields(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	f := newDescribeState(t)
	wrong := func(property any) string {
		p := property.(map[string]any)
		kinds, nullable := p["type"].([]string)
		if p["type"] == "array" || nullable && kinds[0] == "array" || p["contentEncoding"] != nil {
			return "{}"
		}
		return "[]"
	}
	references := map[string]string{"KeyID": f.keyID, "RunID": f.runID, "Key": f.keyID, "Destination": "delivery"}
	for _, name := range slices.Sorted(maps.Keys(actionDocs)) {
		properties := actionDocs[name].schema()["properties"].(map[string]any)
		for field, property := range properties {
			if property.(map[string]any)["type"] == nil {
				continue // Any JSON value is valid.
			}
			input := map[string]json.RawMessage{}
			for _, id := range actionDocs[name].Required {
				if references[id] != "" {
					input[id], _ = json.Marshal(references[id])
				}
			}
			input[field] = json.RawMessage(wrong(property))
			raw, _ := json.Marshal(input)
			_, err := f.call(t, name, string(raw))
			var e *schema.Error
			if !errors.As(err, &e) || e.Field != "/"+field || !strings.HasPrefix(e.Message, "Expected ") {
				t.Errorf("%s ignores %s: %v %+v", name, field, err, e)
			}
		}
		if actionDocs[name].Document == nil {
			continue
		}
		document := properties["YAML"].(map[string]any)["contentSchema"].(map[string]any)["properties"].(map[string]any)
		for field, property := range document {
			raw, _ := json.Marshal(map[string]string{"YAML": field + ": " + wrong(property)})
			_, err := f.call(t, name, string(raw))
			var e *schema.Error
			if !errors.As(err, &e) || e.Field != "/YAML/"+field {
				t.Errorf("%s ignores the setting %s: %v %+v", name, field, err, e)
			}
		}
	}
}

func TestDescribe(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	f := newDescribeState(t)
	all := f.must(t, "action.describe", `{}`).([]actionInfo)
	if len(all) != len(commands) || !slices.IsSortedFunc(all, func(a, b actionInfo) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatalf("listed %d of %d actions", len(all), len(commands))
	}
	one := f.must(t, "action.describe", `{"Action":"credential.set"}`).(actionInfo)
	secret := one.InputSchema["properties"].(map[string]any)["Secret"].(map[string]any)
	if one.Name != "credential.set" || one.Grant != "manage_keys" || !one.Available || !slices.Equal(one.SecretFields, []string{"Secret"}) || len(one.SecretResults) != 0 || secret["writeOnly"] != true {
		t.Errorf("%+v", one)
	}
	b, err := json.Marshal(f.must(t, "action.describe", `{"Action":"key.list"}`))
	if want := `{"Name":"key.list","Grant":"view","Description":"List the virtual keys with their versions, limits and rotations. Never returns a token.","InputSchema":{"$schema":"https://json-schema.org/draft/2020-12/schema","additionalProperties":false,"properties":{},"type":"object"},"Example":{},"ReadOnly":true,"Destructive":false,"SecretFields":[],"SecretResults":[],"Available":true}`; err != nil || string(b) != want {
		t.Errorf("%s", b)
	}
	// The YAML document has its own schema.
	schemaOf := func(action string) *jsonschema.Resolved {
		yaml := actionDocs[action].schema()["properties"].(map[string]any)["YAML"].(map[string]any)
		return resolveSchema(t, yaml["contentSchema"])
	}
	if err := schemaOf("config.apply").Validate(map[string]any{"Providers": map[string]any{"p": map[string]any{"Name": "p", "Mock": true}}}); err != nil {
		t.Error(err)
	}
	if schemaOf("config.preview").Validate(map[string]any{"Provider": map[string]any{}}) == nil {
		t.Error("accepted an unknown setting")
	}
}

// A Go collection without a value is null in JSON. A policy uses null for no
// restriction and an empty list to deny everything, so clients must be able to
// send null and to send the settings that config.get returned.
func TestSchemasAcceptNullCollections(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	f := newDescribeState(t)
	input := func(action string) *jsonschema.Resolved { return resolveSchema(t, actionDocs[action].schema()) }
	validate := func(s *jsonschema.Resolved, raw string) error {
		var value any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			t.Fatal(err)
		}
		return s.Validate(value)
	}
	for _, tc := range []struct{ action, input string }{
		{"policy.set", `{"Access":{"Models":null,"MaxRetentionDays":null}}`},
		{"alias.set", `{"Name":"nullable","Strategy":"","Rules":null,"Routes":[{"Provider":"mock","Model":"m","Features":null}]}`},
		{"key.update", `{"KeyID":"` + f.keyID + `","MicroUSD":null,"Models":null}`},
		{"credential.set", `{"Name":"cred","Provider":"real","Secret":"fixture","Users":null}`},
	} {
		if err := validate(input(tc.action), tc.input); err != nil {
			t.Errorf("%s: %v", tc.action, err)
		}
		f.must(t, tc.action, tc.input)
	}
	for _, tc := range []struct{ action, input string }{
		{"alias.set", `{"Name":"a","Routes":null}`},
		{"key.derive", `{"KeyID":"` + f.keyID + `","ExpiresAt":null}`},
	} {
		if validate(input(tc.action), tc.input) == nil {
			t.Errorf("%s: the schema accepted null for a required field", tc.action)
		}
		if _, err := f.call(t, tc.action, tc.input); err == nil {
			t.Errorf("%s accepted null for a required field", tc.action)
		}
	}

	f.must(t, "policy.set", `{"Limits":{"Windows":[{"Period":"daily","Amount":1,"Reset":"00:00","TimeZone":"UTC","Action":"block"}]},"Guard":{"Rules":[{"ID":"r","Pattern":"x","Action":"mask"}]}}`)
	document, err := json.Marshal(f.must(t, "config.get", `{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(document), "null") {
		t.Fatal("the settings contain no null")
	}
	if err := validate(resolveSchema(t, inputNotes.JSON(schema.Object{Type: reflect.TypeFor[settings]()})), string(document)); err != nil {
		t.Errorf("config.get: %v", err)
	}
	yaml, _ := json.Marshal(map[string]string{"YAML": string(document)})
	f.must(t, "config.preview", string(yaml))
}

func TestDescribeAvailability(t *testing.T) {
	t.Parallel()
	check := func(g *gateway, want map[string]bool) {
		t.Helper()
		for action, available := range want {
			if g.available(action) != available {
				t.Errorf("%s: want %v", action, available)
			}
		}
	}
	check(&gateway{}, map[string]bool{"alias.set": true, "key.schedule": true, "action.describe": true, "oidc.login": false, "hybrid.status": false})
	approved := func(string) bool { return true }
	managed := &gateway{approved: approved}
	check(managed, map[string]bool{"alias.set": true, "action.describe": true, "config.apply": true, "monitor.configure": true, "status.get": true, "service.create": true, "key.schedule": false, "login": false, "backup.restore": false})
	// The published value and the boundary of the managed installation agree. A
	// service account differs only in the identity actions, where the denial
	// names the caller and not the deployment.
	person, service := externalCaller{member: testMember("subject"), approved: approved}, externalCaller{member: testMember("subject"), token: "service", approved: approved}
	personal := []string{"team.create", "workspace.create", "service.create", "service.revoke"}
	for action := range commands {
		input := actionDocs[action].Example
		available := managed.available(action)
		if person.permits(action, "workspace", json.RawMessage(input)) != available {
			t.Errorf("%s: availability %v differs from the boundary for the example %s", action, available, input)
		}
		if service.permits(action, "workspace", json.RawMessage(input)) != (available && !slices.Contains(personal, action)) {
			t.Errorf("%s: unexpected boundary for a service account", action)
		}
		if available && slices.Contains(personal, action) && !errors.Is(service.denial(action, "", nil), identity.ErrPersonRequired) {
			t.Errorf("%s: the denial does not name the caller", action)
		}
	}
}

func TestMissingProviderOrigin(t *testing.T) { //nolint:paralleltest // Changes the process environment.
	f := newDescribeState(t)
	t.Setenv("SECRET_STORES", `[{"Workspace":"`+f.owner.Workspace+`","Ref":"incomplete","Purpose":"provider","Backend":"vault","Endpoint":"https://vault.example.test","Mount":"kv","Secret":"s","Field":"value","TokenEnv":"DELIVERY_TOKEN"}]`)
	_, err := f.call(t, "credential.set", `{"Name":"c","Provider":"real","Ref":"incomplete"}`)
	var problem *schema.Error
	if !errors.As(err, &problem) || problem.Field != "/Ref" || problem.Message != "This secret reference has no approved origin." || !strings.Contains(problem.Hint, "Origin") {
		t.Fatal(err)
	}
}

func TestInputProblems(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	f := newDescribeState(t)
	const describe = "Call action.describe with "
	route := func(fields string) string { return `{"Name":"a","Routes":[` + fields + `]}` }
	for _, tc := range []struct {
		action, input, code, field, message, hint string
	}{
		{"alias.set", `{"Nam":"a"}`, "invalid_input", "/Nam", "This field is unknown.", "Did you mean Name?"},
		{"alias.set", `{"Name":5}`, "invalid_input", "/Name", "Expected a string.", describe},
		{"alias.set", route(``), "invalid_input", "/Routes", "An alias needs at least one route.", describe},
		{"alias.set", route(`{"Provider":"mock","Model":"m"},{"Provider":"absent","Model":"m"}`), "invalid_input", "/Routes/1/Provider", "This provider does not exist in the workspace.", "provider.list"},
		{"alias.set", route(`{"Provider":"real","Model":"m"}`), "invalid_input", "/Routes/0/Key", "This provider needs a credential.", "credential.list"},
		{"alias.set", route(`{"Provider":"real","Model":"m","Key":"absent"}`), "invalid_input", "/Routes/0/Key", "This credential does not exist for the provider of the route.", "credential.set"},
		{"alias.set", route(`{"Provider":"mock","Model":"m","InputUSD":"-1"}`), "invalid_input", "/Routes/0/InputUSD", "A price must be a nonnegative decimal string in USD.", "per token"},
		{"alias.set", route(`{"Provider":"mock","Model":"m","Weight":-1}`), "invalid_input", "/Routes/0/Weight", "This number must not be negative.", describe},
		{"alias.set", route(`{"Provider":"mock","Model":"m"},{"Provider":"real","Key":"cred","Model":"m"}`), "invalid_input", "/Routes/1/Provider", "An alias cannot mix Mock and real providers.", "Mock"},
		{"alias.set", `{"Name":"a","Strategy":"random","Routes":[{"Provider":"mock","Model":"m"}]}`, "invalid_input", "/Strategy", "This value must be one of: priority, cost, latency, availability.", describe},
		{"provider.set", `{"Name":"p","BaseURL":"http://example.org"}`, "invalid_input", "/BaseURL", "The base URL must use HTTPS. Plain HTTP is valid only for localhost or a loopback address.", describe},
		{"provider.set", `{"Name":"p"}`, "invalid_input", "/BaseURL", "A real provider needs a base URL.", "catalog.search"},
		{"provider.set", `{"Name":"mock","Mock":true,"CreateOnly":true}`, "conflict", "/Name", "A provider with this name already exists.", "CreateOnly"},
		{"provider.set", `{"Name":"real","BaseURL":"https://other.example.test"}`, "invalid_input", "/BaseURL", "The base URL cannot change while credentials use this provider.", "credential.revoke"},
		{"provider.delete", `{"Name":"real"}`, "invalid_input", "/Name", "A credential or an alias still uses this provider.", "credential.revoke"},
		{"provider.delete", `{}`, "invalid_input", "/Name", "This provider does not exist in the workspace.", "provider.list"},
		{"credential.set", `{"Name":"c","Provider":"real"}`, "invalid_input", "/Secret", "Set exactly one of Secret and Ref.", "SECRET_STORES"},
		{"credential.set", `{"Name":"c","Provider":"real","Ref":"absent"}`, "invalid_input", "/Ref", "This secret reference is not configured for the workspace.", "SECRET_STORES"},
		{"credential.set", `{"Name":"c","Provider":"real","Ref":"elsewhere"}`, "invalid_input", "/Ref", "This secret reference is not approved for the origin of this provider.", "Origin"},
		{"credential.set", `{"Name":"c","Provider":"mock","Secret":"x"}`, "invalid_input", "/Provider", "A Mock provider does not use credentials.", describe},
		{"policy.set", `{"Limits":{"Windows":[{"Period":"daily","Reset":"24:00","TimeZone":"UTC","Action":"block"}]}}`, "invalid_input", "/Limits/Windows/0/Reset", "The reset time must use the 24-hour format HH:MM.", "00:00"},
		{"policy.set", `{"Guard":{"Rules":[{"ID":"r","Pattern":"(","Action":"mask"}]}}`, "invalid_input", "/Guard/Rules/0/Pattern", "The pattern must be a Go (RE2) regular expression that does not match empty text.", "RE2"},
		{"policy.set", `{"Access":{"CIDRs":["192.0.2.0/24","x"]}}`, "invalid_input", "/Access/CIDRs/1", "This value must be an IP address or a CIDR network.", "192.0.2.0/24"},
		{"policy.set", `{"Customer":"c","Priorities":["fast"]}`, "invalid_input", "/Priorities/0", "The workspace queue does not define this priority.", "Queue.Priorities"},
		{"policy.set", `{"Key":"foreign"}`, "permission_denied", "", "", ""},
		{"config.preview", `{"YAML":"Queue:\n  Depth: 1\n Policy: hidden-value"}`, "invalid_input", "/YAML", "The document is not valid YAML near line 2.", describe},
		{"config.preview", `{"YAML":"Queue:\n  Depth: 1\n  depth: 2"}`, "invalid_input", "/YAML", "This mapping has the same key more than once. Upper and lower case do not differ. See line 3.", describe},
		{"config.preview", `{"YAML":"Aliases: {a: {Name: a, Routes: [{Provider: gone, Model: m}]}}\nProviders: {real: {Name: real, BaseURL: 'https://real.example.test'}}"}`, "invalid_input", "/YAML/Aliases/a/Routes/0/Provider", "This provider does not exist in the workspace.", "provider.list"},
		{"config.preview", `{"YAML":"Aliases: {a: {Name: a, Route: []}}"}`, "invalid_input", "/YAML/Aliases/a/Route", "This field is unknown.", "Did you mean Routes?"},
		{"config.preview", `{"YAML":"Providers: {}"}`, "invalid_input", "/YAML/Providers", "A saved credential needs a provider that these settings remove or change to Mock.", "credential.revoke"},
		{"config.preview", `{"YAML":"Providers: {p: {Name: p, ApiKey: hidden-value}}"}`, "invalid_input", "/YAML", "The document contains a field name or a provider URL that can hold a credential.", "credential.set"},
		{"config.preview", `{}`, "invalid_input", "/YAML", "The document must be one YAML mapping.", describe},
		{"config.rollback", `{"Version":9}`, "invalid_input", "/Version", "This revision does not exist.", "config.history"},
		{"config.apply", `{"YAML":"Providers: {real: {Name: real, BaseURL: 'https://real.example.test'}}","Confirmation":"stale"}`, "preview_required", "/Confirmation", "The confirmation does not match a preview of the current settings.", "Preview"},
		{"key.issue", `{"MicroUSD":-5}`, "invalid_input", "/MicroUSD", "A cap must not be negative.", "Use 0"},
		{"key.issue", `{"ExpiresAt":"2001-01-01T00:00:00Z"}`, "invalid_input", "/ExpiresAt", "The expiry must be in the future.", describe},
		{"key.issue", `{"Owner":"absent"}`, "permission_denied", "", "", ""},
		{"key.derive", `{"KeyID":"` + f.keyID + `"}`, "invalid_input", "/ExpiresAt", "A derived key needs an expiry.", describe},
		{"key.rotate", `{}`, "permission_denied", "/KeyID", "This field is required and must not be empty.", describe},
		{"key.rotate", `{"KeyID":"` + f.keyID + `","Destination":"delivery"}`, "invalid_input", "/Destination", "Only key.schedule accepts a delivery destination.", describe},
		{"key.schedule", `{"KeyID":"` + f.keyID + `","Destination":"absent","At":"2090-01-01T00:00:00Z"}`, "invalid_input", "/Destination", "This delivery destination is not configured for the workspace.", "SECRET_STORES"},
		{"tool.record", `{"RunID":"` + f.runID + `","RequestID":"r","CallID":"c","Name":"n","Outcome":"ok"}`, "invalid_input", "/Outcome", "This value must be one of: success, failed, blocked.", describe},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer"}`, "invalid_input", "/Permissions", "A service account needs at least one permission.", "manage_keys"},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer","Permissions":["view"],"ExpiresAt":"2001-01-01T00:00:00Z"}`, "invalid_input", "/ExpiresAt", "The expiry must be in the future and at most 365 days away.", "Omit ExpiresAt"},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer","Permissions":["view"],"ExpiresAt":"9001-01-01T00:00:00Z"}`, "invalid_input", "/ExpiresAt", "The expiry must be in the future and at most 365 days away.", "Omit ExpiresAt"},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer","Permissions":["view"],"ExpiresAt":"tomorrow"}`, "invalid_input", "/ExpiresAt", "Expected a date and time in RFC 3339 format, such as 2026-01-31T09:00:00Z.", describe},
		{"service.create", `{"Name":"s","Scope":"absent","Role":"viewer","Permissions":["view"],"ExpiresAt":"2001-01-01T00:00:00Z"}`, "permission_denied", "", "", ""},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer","Permissions":["read"]}`, "permission_denied", "/Permissions/0", "This value must be one of: view, use, manage, manage_keys.", describe},
		{"service.create", `{"Name":"s","Scope":"` + f.team + `","Role":"viewer","Permissions":["manage"]}`, "permission_denied", "", "", ""},
		{"team.create", `{"Name":" ","Organization":"o"}`, "invalid_input", "/Name", "The name must have 1 to 128 bytes.", describe},
		{"team.create", `{"Name":"t","OrganizationID":"o"}`, "permission_denied", "/OrganizationID", "This field is unknown.", "Did you mean Organization?"},
		{"invite", `{"Email":"no address","Scope":"` + f.team + `","Role":"member"}`, "invalid_input", "/Email", "This value must be one plain email address.", "person@example.org"},
		{"role.bind", `{"User":"u","Scope":"s","Role":"root"}`, "permission_denied", "/Role", "This value must be one of: owner, admin, member, viewer.", describe},
		{"role.bind", `{"User":"u","Scope":"s","Role":"admin"}`, "permission_denied", "", "", ""},
		{"model.set", `{"Provider":"real","ID":"m","InputUSD":"1e-6"}`, "invalid_input", "/InputUSD", "A price must be a nonnegative decimal string in USD per token, without an exponent.", "0.0000025"},
		{"model.set", `{"Provider":"real","ID":"m","CachedUSD":"free"}`, "invalid_input", "/CachedUSD", "A price must be a nonnegative decimal string in USD per token, without an exponent.", "0.0000025"},
		{"model.set", `{"Provider":"real","ID":"m","Tiers":[{"AboveInput":10,"InputUSD":"1"},{"AboveInput":20,"CacheWriteUSD":"-1"}]}`, "invalid_input", "/Tiers/1/CacheWriteUSD", "A price must be a nonnegative decimal string in USD per token, without an exponent.", "0.0000025"},
		{"model.set", `{"Provider":"real","ID":"m","Tiers":[{"AboveInput":10,"Input":"1"}]}`, "invalid_input", "/Tiers/0", "A tier needs at least one rate.", "InputUSD"},
		{"model.set", `{"Provider":"real","ID":"m","Clear":["InputUSD","Price"]}`, "invalid_input", "/Clear/1", "This name is not a catalog value that Clear can remove.", "OutputUSD"},
		{"model.set", `{"Provider":"real","ID":"m","InputUSD":"1","Clear":["InputUSD"]}`, "invalid_input", "/Clear/0", "The same input sets this value.", "not both"},
		{"model.set", `{"Provider":"real","ID":"m","Clear":["InputUSD","InputUSD"]}`, "invalid_input", "/Clear/1", "Clear names this value more than once.", describe},
		{"alias.set", route(`{"Provider":"mock","Model":"m","Tiers":[{"AboveInput":20,"InputUSD":"1"},{"AboveInput":10,"InputUSD":"2"}]}`), "invalid_input", "/Routes/0/Tiers/1/AboveInput", "Each threshold must be positive and higher than the threshold of the previous tier.", "Order"},
		{"alias.set", route(`{"Provider":"mock","Model":"m","Free":true,"Tiers":[{"AboveInput":20,"OutputUSD":"1"}]}`), "invalid_input", "/Routes/0/Tiers/0/OutputUSD", "A free route cannot have a price.", "Free"},
		{"provider.set", `{"Name":"p","Mock":true,"Auth":"basic"}`, "invalid_input", "/Auth", "This value must be one of: bearer.", describe},
		{"provider.set", `{"Name":"p","Mock":true,"SessionHeader":"authorization"}`, "invalid_input", "/SessionHeader", "This value must be one of: x-opencode-session.", describe},
		{"model.resolve", `{"Provider":"real","ID":"m","Proposal":"p"}`, "invalid_input", "/Decision", "This value must be one of: accept, keep.", describe},
		{"model.resolve", `{"Provider":"real","ID":"m","Decision":"keep"}`, "invalid_input", "/Proposal", "A decision needs the proposal that it answers.", "model.review"},
		{"model.resolve", `{"Provider":"real","ID":"absent","Proposal":"p","Decision":"keep"}`, "invalid_input", "/ID", "This model has no price change to decide.", "model.review"},
		{"model.compare", `{"Models":[{"Provider":"p","ID":"m"}]}`, "invalid_input", "/Models", "Select from 2 to 32 models.", describe},
		{"monitor.configure", `{"Rules":[{"Name":"r","Kind":"budget","Threshold":80,"Destination":"ops","MaxAttempts":5}]}`, "invalid_input", "/Rules/0/Destination", "This webhook destination is not configured for the workspace.", "WEBHOOKS"},
		{"monitor.configure", `{"Rules":[{"Name":"r","Kind":"budget","Threshold":80,"MaxAttempts":5}]}`, "invalid_input", "/Rules/0/Destination", "Delivery attempts need a webhook destination.", "Omit Destination and MaxAttempts"},
		{"monitor.configure", `{"Rules":[{"Name":"r","Kind":"budget","Threshold":80,"Destination":"ops"}]}`, "invalid_input", "/Rules/0/MaxAttempts", "This number must be from 1 to 20.", describe},
		{"monitor.configure", `{"Rules":[{"Name":"r","Kind":"budget","Threshold":800}]}`, "invalid_input", "/Rules/0/Threshold", "A budget threshold is a percentage and must be at most 100.", describe},
		{"monitor.configure", `{"Publish":[{"Provider":"p","Model":"m","Label":"l","Fields":["health","cost"]}]}`, "invalid_input", "/Publish/0/Fields/1", "This value must be one of: health, availability, incidents, updated.", describe},
		{"usage.get", `{"GroupBy":"region"}`, "invalid_input", "/GroupBy", "This value must be workspace, user, team, customer, key, providerkey, model, alias, provider, account, run or tag:NAME.", describe},
		{"billing.set", `{"Account":"a","Currency":"EUR","From":"2030-01-01T00:00:00Z","To":"2030-01-02T00:00:00Z","MicroUSD":0}`, "invalid_input", "/Currency", "The currency must be USD.", describe},
		{"simulate", `{"Key":"` + f.keyID + `","Text":"x","Body":{}}`, "invalid_input", "/Body", "Body cannot be used with Text or MaxTokens.", "Body"},
		{"playground", `{"Token":"t","Text":"x","Models":["a"]}`, "invalid_input", "/Confirm", "Set Confirm to true.", "cost money"},
		{"hybrid.replay", `{"ID":"absent"}`, "invalid_input", "/ID", "No held event has this ID.", "hybrid.status"},
		{"action.describe", `{"Action":"alias.sets"}`, "invalid_input", "/Action", "This action does not exist.", "Did you mean alias.set?"},
	} {
		_, err := f.call(t, tc.action, tc.input)
		if err == nil {
			t.Errorf("%s accepted %s", tc.action, tc.input)
			continue
		}
		rpc := managementError("id", err)
		value, detailErr := rpc.Details()[0].Value()
		if detailErr != nil {
			t.Fatal(detailErr)
		}
		got := value.(*v1.Failure)
		if rpc.Message() != tc.code || got.Code != tc.code || got.Field != tc.field || got.Message != tc.message || !strings.Contains(got.Hint, tc.hint) || (tc.hint == "") != (got.Hint == "") {
			t.Errorf("%s %s: %+v", tc.action, tc.input, got)
		}
		if strings.Contains(got.String(), "hidden-value") {
			t.Errorf("%s repeated an input value", tc.action)
		}
	}
}

// A caller without the view permission learns that a change conflicts, but not
// the name of the setting.
func TestSettingsConflictHidesNames(t *testing.T) { //nolint:paralleltest // Not parallel: the fixture sets environment variables.
	f := newDescribeState(t)
	f.must(t, "credential.revoke", `{"Name":"cred"}`)
	f.must(t, "provider.set", `{"Name":"real","BaseURL":"https://real.example.test"}`)
	f.must(t, "alias.set", `{"Name":"hidden-alias","Routes":[{"Provider":"real","Model":"m"}]}`)
	const requireKey = `{"Name":"real","BaseURL":"https://real.example.test","RequiresKey":true}`
	problem := func(actor string) *schema.Error {
		t.Helper()
		_, err := f.g.configure(f.s, actor, f.owner.Workspace, "provider.set", json.RawMessage(requireKey), time.Now())
		var e *schema.Error
		if !errors.As(err, &e) || !errors.Is(err, errInvalid) || e.Field != "" || e.Message != "This change conflicts with another setting of the workspace." {
			t.Fatalf("%v %+v", err, e)
		}
		return e
	}
	if hint := problem(f.owner.Actor).Hint; !strings.Contains(hint, "/Aliases/hidden-alias/Routes/0/Key") {
		t.Error(hint)
	}
	if hint := problem("operator").Hint; strings.Contains(hint, "hidden") {
		t.Error(hint)
	}
}

func TestManagementFailureDetails(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	ws := person.Workspace
	call := func(bearer, workspace, action, input string) *v1.Failure {
		t.Helper()
		req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: workspace, InputJson: input})
		if bearer != "" {
			req.Header().Set("Authorization", "Bearer "+bearer)
		}
		_, err := g.Execute(t.Context(), req)
		var rpc *connect.Error
		if !errors.As(err, &rpc) {
			t.Fatalf("%s: %v", action, err)
		}
		value, err := rpc.Details()[0].Value()
		if err != nil {
			t.Fatal(err)
		}
		return value.(*v1.Failure)
	}
	check := func(got *v1.Failure, code, field, message, hint string) {
		t.Helper()
		if got.Code != code || got.Field != field || got.Message != message || !strings.Contains(got.Hint, hint) || (hint == "") != (got.Hint == "") {
			t.Errorf("unexpected failure %+v", got)
		}
	}
	const bad = `{"Name":1}`
	// The grant checks come first, and a refusal does not describe the input.
	check(call("", ws, "alias.set", bad), "authentication_required", "", "", "")
	check(call(token, ws, "alias.set", bad), "authentication_required", "", "", "")
	check(call(person.Token, newID(), "alias.set", bad), "permission_denied", "", "", "")
	check(call(person.Token, "", "alias.set", bad), "permission_denied", "", "This action needs a workspace.", "identity.list")
	check(call(person.Token, ws, "alias.set", bad), "invalid_input", "/Name", "Expected a string.", "action.describe")
	check(call(person.Token, ws, "alias.set", "[]"), "invalid_input", "", "The input must be one JSON object.", "action.describe")
	check(call(person.Token, ws, "aliases.set", "{}"), "invalid_input", "", "This action does not exist.", "Did you mean alias.set?")
	check(call(person.Token, ws, "", "{}"), "invalid_input", "", "Set exactly one of action and operation.", "action.describe")
	check(call(person.Token, ws, "playground", `{}`), "invalid_input", "/Confirm", "Set Confirm to true.", "cost money")
	check(call(person.Token, ws, "model.sync", `{"Provider":"absent"}`), "invalid_input", "/Provider", "This real provider does not exist in the workspace.", "provider.list")
	check(call("", "", "oidc.login", `{"Tokn":"x"}`), "invalid_input", "/Tokn", "This field is unknown.", "Did you mean Token?")
	// A request of a different workspace and an absent request look the same.
	foreign := newID()
	if err := g.db.Update(t.Context(), func(s *state) error {
		s.Requests = map[string]*trace{foreign: {ID: foreign, Workspace: "other"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{foreign, newID()} {
		check(call(person.Token, ws, "request.get", `{"ID":"`+id+`"}`), "resource_unavailable", "", "", "")
	}
	// A wrong password must not reveal whether the account exists.
	for _, email := range []string{"owner@example.test", "absent@example.test"} {
		check(call("", "", "login", `{"Email":"`+email+`","Password":"short"}`), "authentication_required", "", "", "")
	}
	res, err := g.Execute(t.Context(), func() *connect.Request[v1.ExecuteRequest] {
		req := connect.NewRequest(&v1.ExecuteRequest{Operation: v1.ManagementAction_MANAGEMENT_ACTION_ACTION_DESCRIBE})
		req.Header().Set("Authorization", "Bearer "+person.Token)
		return req
	}())
	var list []actionInfo
	if err != nil || json.Unmarshal([]byte(res.Msg.ResultJson), &list) != nil || len(list) != len(commands) {
		t.Fatal("no action list", err)
	}
}

func TestManagedDenialExplainsDeployment(t *testing.T) {
	t.Parallel()
	approved := func(string) bool { return false }
	for _, tc := range []struct{ action, ws, input, field, message string }{
		{"backup.restore", "w", "{}", "", "This action is not available on this deployment."},
		{"monitor.configure", "w", `{"Rules":[{"Name":"a","Kind":"budget","Threshold":80},{"Name":"b","Destination":"ops"}],"Publish":[{}]}`, "/Rules/1/Destination", "This deployment does not support webhooks."},
		{"monitor.configure", "w", `{"Publish":[{"Label":"l"}]}`, "/Publish", "This deployment has no public status page."},
		{"monitor.configure", "w", `{"Rules":{}}`, "/Rules", "Expected an array."},
		{"alias.set", "", "{}", "", "This action needs a workspace."},
		{"credential.set", "w", `{"Name":"c","Provider":"p","Ref":"r"}`, "/Ref", "This deployment does not support secret references."},
		{"provider.set", "w", `{"Name":"p","BaseURL":"https://a.example"}`, "/BaseURL", "This deployment accepts a Mock provider, or a provider with RequiresKey set to true and an approved HTTPS base URL."},
		{"provider.set", "w", `{"Name":1}`, "/Name", "Expected a string."},
		{"secret-action", "w", "{}", "", "This action does not exist."},
	} {
		for _, c := range []externalCaller{{member: testMember("subject"), approved: approved}, {member: testMember("subject"), token: "service", approved: approved}} {
			raw := json.RawMessage(tc.input)
			err := c.denial(tc.action, tc.ws, raw)
			var e *schema.Error
			if c.permits(tc.action, tc.ws, raw) || !errors.Is(err, errDenied) || !errors.As(err, &e) || e.Field != tc.field || e.Message != tc.message || strings.Contains(e.Hint, "secret-action") {
				t.Errorf("%s: %v %+v", tc.action, err, e)
			}
		}
	}
	// A caller without exactly one verified identity gets no explanation.
	var e *schema.Error
	if err := (externalCaller{approved: approved}).denial("alias.set", "w", json.RawMessage(`{"Name":1}`)); !errors.Is(err, errDenied) || errors.As(err, &e) {
		t.Errorf("explained the denial of an anonymous caller: %v", err)
	}
}

func TestHostedMonitorFallbackMetricHintsMatchRuleKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind    monitor.Kind
		allowed []string
		forbid  string
	}{
		{kind: monitor.PoolCapacity, allowed: []string{"unavailable", "depletion"}, forbid: "requests"},
		{kind: monitor.Anomaly, allowed: []string{"requests", "tokens", "cost", "error_rate"}, forbid: "depletion"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			raw := json.RawMessage(`{"Rules":[{"Name":"r","Kind":"` + string(tc.kind) + `","Metric":"historical","Threshold":"50"}]}`)
			for _, fallback := range []struct {
				name string
				call func() error
			}{
				{name: "denial", call: func() error {
					return (externalCaller{member: testMember("subject")}).denial("monitor.configure", "w", raw)
				}},
				{name: "explain", call: func() error {
					return explain("monitor.configure", raw, errDenied)
				}},
			} {
				t.Run(fallback.name, func(t *testing.T) {
					err := fallback.call()
					var inputErr *schema.Error
					if !errors.As(err, &inputErr) || inputErr.Field != "/Rules/0/Metric" {
						t.Fatalf("unexpected metric fallback: %v", err)
					}
					for _, value := range tc.allowed {
						if !strings.Contains(inputErr.Message, value) {
							t.Errorf("metric hint omits valid value %q: %s", value, inputErr.Message)
						}
					}
					if strings.Contains(inputErr.Message, tc.forbid) {
						t.Errorf("metric hint recommends disallowed value %q: %s", tc.forbid, inputErr.Message)
					}
				})
			}
		})
	}
	t.Run("unknown rule kind", func(t *testing.T) {
		raw := json.RawMessage(`{"Rules":[{"Name":"r","Metric":"historical","Threshold":"50"}]}`)
		err := (externalCaller{member: testMember("subject")}).denial("monitor.configure", "w", raw)
		var inputErr *schema.Error
		if !errors.As(err, &inputErr) || inputErr.Field != "/Rules/0/Metric" {
			t.Fatalf("unexpected metric fallback: %v", err)
		}
		if strings.Contains(inputErr.Message, "requests") || strings.Contains(inputErr.Message, "depletion") {
			t.Fatalf("metric hint guesses values without a rule kind: %s", inputErr.Message)
		}
	})
	t.Run("case-equivalent rule keys", func(t *testing.T) {
		raw := json.RawMessage(`{"Rules":[{"Name":"r","Kind":"anomaly","Metric":"historical","Threshold":"50"}],"rules":[{"Name":"r","Kind":"pool","Metric":"historical","Threshold":"50"}]}`)
		for _, fallback := range []struct {
			name string
			call func() error
		}{
			{name: "denial", call: func() error {
				return (externalCaller{member: testMember("subject")}).denial("monitor.configure", "w", raw)
			}},
			{name: "explain", call: func() error {
				return explain("monitor.configure", raw, errDenied)
			}},
		} {
			t.Run(fallback.name, func(t *testing.T) {
				err := fallback.call()
				var inputErr *schema.Error
				if !errors.As(err, &inputErr) || inputErr.Field != "/Rules/0/Metric" {
					t.Fatalf("unexpected metric fallback: %v", err)
				}
				for _, value := range []string{"requests", "depletion", "unavailable"} {
					if strings.Contains(inputErr.Message, value) {
						t.Errorf("ambiguous metric hint includes %q: %s", value, inputErr.Message)
					}
				}
			})
		}
	})
}
