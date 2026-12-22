// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// wantClasses is the classification table of
// docs/protos-ownsand-api-contract.md#billing, by service and method name.
// It is written out independently of rpcClasses so that a change to either
// fails the test.
var wantClasses = map[string]map[string]RPCClass{
	"OrganizationService": {
		"CreateOrganization": RPCClassNotBilled, "GetOrganization": RPCClassB, "ListOrganizations": RPCClassNotBilled,
		"DeleteOrganization": RPCClassA, "TransferOwnership": RPCClassA,
	},
	"MemberService": {
		"CreateInvitation": RPCClassA, "ListInvitations": RPCClassB, "RevokeInvitation": RPCClassA, "AcceptInvitation": RPCClassNotBilled,
		"ListMembers": RPCClassB, "UpdateMemberRole": RPCClassA, "RemoveMember": RPCClassA,
	},
	"DeviceService": {
		"CreateEnrollmentToken": RPCClassA, "ListEnrollmentTokens": RPCClassB, "RevokeEnrollmentToken": RPCClassA,
		"ListDevices": RPCClassB, "GetDevice": RPCClassB, "UpdateDeviceLimits": RPCClassA, "ReplaceDeviceLimits": RPCClassA,
		"RemoveDevice": RPCClassA, "GetAgentVersionPolicy": RPCClassB, "UpdateAgentVersionPolicy": RPCClassA,
	},
	"ApiKeyService": {"CreateApiKey": RPCClassA, "ListApiKeys": RPCClassB, "RevokeApiKey": RPCClassA},
	"SandboxService": {
		"CreateSandbox": RPCClassA, "GetSandbox": RPCClassB, "GetSandboxByCreateRequest": RPCClassB,
		"ListSandboxes": RPCClassB, "DeleteSandbox": RPCClassA,
		"PauseSandbox": RPCClassA, "ResumeSandbox": RPCClassA,
	},
	"SnapshotService": {
		"CreateSnapshot": RPCClassA, "GetSnapshot": RPCClassB, "ListSnapshots": RPCClassB, "DeleteSnapshot": RPCClassA,
		"ExportSnapshot": RPCClassA, "CreateTemplate": RPCClassA, "ListTemplates": RPCClassB, "DeleteTemplate": RPCClassA,
	},
	"DataPathService": {"GetIceServers": RPCClassB, "OpenSession": RPCClassA, "AuthorizeRelay": RPCClassA},
	"RelayService":    {"Exec": RPCClassA, "AttachExec": RPCClassA, "ReadFile": RPCClassA, "WriteFile": RPCClassA},
	"AgentService": {
		"Enroll": RPCClassA, "CreateChallenge": RPCClassNotBilled, "Authenticate": RPCClassNotBilled,
		"ConfirmRemoval": RPCClassNotBilled, "Channel": RPCClassNotBilled,
	},
	"RelayAgentService": {"Connect": RPCClassNotBilled},
	"GuestService":      {"CheckReady": RPCClassNotBilled, "SetClock": RPCClassNotBilled, "Serve": RPCClassNotBilled},
	"BillingService": {
		"GetBillingStatus": RPCClassNotBilled, "GetBillingUsage": RPCClassNotBilled, "ListLinkableBillingAccounts": RPCClassNotBilled,
		"LinkBillingAccount": RPCClassNotBilled, "UnlinkBillingAccount": RPCClassNotBilled,
	},
}

// generatedProcedures walks every service descriptor of the generated
// delino.ownsand.v1 package (the services that ownsandv1connect serves) and
// returns each procedure with its service and method name.
func generatedProcedures(t *testing.T) map[string][2]string {
	t.Helper()
	// Referencing the package registers its files.
	_ = ownsandv1.File_delino_ownsand_v1_billing_proto
	out := map[string][2]string{}
	protoregistry.GlobalFiles.RangeFilesByPackage("delino.ownsand.v1", func(fd protoreflect.FileDescriptor) bool {
		services := fd.Services()
		for i := range services.Len() {
			sd := services.Get(i)
			methods := sd.Methods()
			for j := range methods.Len() {
				md := methods.Get(j)
				out[fmt.Sprintf("/%s/%s", sd.FullName(), md.Name())] = [2]string{string(sd.Name()), string(md.Name())}
			}
		}
		return true
	})
	if len(out) == 0 {
		t.Fatal("no generated OwnSand services found")
	}
	return out
}

// classificationProblems returns every way in which one generated procedure
// disagrees with the two tables, so that one run names all the entries that a
// new RPC needs. got is the class that rpcClasses gives the procedure, names
// are its service and method name, and want is the expected table.
func classificationProblems(procedure string, names [2]string, got RPCClass, want map[string]map[string]RPCClass) []string {
	var problems []string
	if got == RPCClassUnclassified {
		problems = append(problems, fmt.Sprintf("%s is not classified; add it to rpcClasses and the protos contract billing table", procedure))
	}
	expected, ok := want[names[0]][names[1]]
	if !ok {
		problems = append(problems, fmt.Sprintf("%s is missing from wantClasses, the expected contract table of this test", procedure))
	}
	if ok && got != RPCClassUnclassified && got != expected {
		problems = append(problems, fmt.Sprintf("%s is %v, the contract says %v", procedure, got, expected))
	}
	return problems
}

// TestClassifyEveryGeneratedProcedure fails when a generated RPC is not
// classified, or is classified differently from the contract table.
func TestClassifyEveryGeneratedProcedure(t *testing.T) {
	t.Parallel()
	procedures := generatedProcedures(t)
	for procedure, names := range procedures {
		t.Run(procedure, func(t *testing.T) {
			for _, problem := range classificationProblems(procedure, names, ClassifyRPC(procedure), wantClasses) {
				t.Error(problem)
			}
		})
	}
	// No stale entries: every classified procedure and every expected entry
	// exists in the generated code.
	for procedure := range rpcClasses {
		if _, ok := procedures[procedure]; !ok {
			t.Errorf("rpcClasses lists %s, which no generated service has", procedure)
		}
	}
	n := 0
	for _, methods := range wantClasses {
		n += len(methods)
	}
	if n != len(procedures) {
		t.Errorf("the expected table has %d procedures, the generated services %d", n, len(procedures))
	}
}

// TestClassifyReportsEveryMissingEntry checks classificationProblems with a
// synthetic procedure that is missing from neither, one or both tables.
func TestClassifyReportsEveryMissingEntry(t *testing.T) {
	t.Parallel()
	const procedure = "/delino.ownsand.v1.ExampleService/Create"
	names := [2]string{"ExampleService", "Create"}
	listed := map[string]map[string]RPCClass{"ExampleService": {"Create": RPCClassA}}
	for _, tc := range []struct {
		name string
		got  RPCClass
		want map[string]map[string]RPCClass
		// problems holds one substring for each expected problem, in order.
		problems []string
	}{
		{name: "in both tables", got: RPCClassA, want: listed},
		{name: "missing from both tables", got: RPCClassUnclassified, problems: []string{"rpcClasses", "wantClasses"}},
		{name: "missing from rpcClasses", got: RPCClassUnclassified, want: listed, problems: []string{"rpcClasses"}},
		{name: "missing from wantClasses", got: RPCClassA, problems: []string{"wantClasses"}},
		{name: "different class", got: RPCClassB, want: listed, problems: []string{"is class_b, the contract says class_a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := classificationProblems(procedure, names, tc.got, tc.want)
			if len(got) != len(tc.problems) {
				t.Fatalf("problems = %q, want %d", got, len(tc.problems))
			}
			for i, part := range tc.problems {
				if !strings.Contains(got[i], procedure) || !strings.Contains(got[i], part) {
					t.Errorf("problem %d = %q, want %s and %q", i, got[i], procedure, part)
				}
			}
		})
	}
}

// protosContract is the contract that publishes the classification table,
// relative to this package.
const protosContract = "../../../../docs/protos-ownsand-api-contract.md"

var (
	// parenthetical is a note in a table cell. A note can repeat a method
	// name, so it is removed before the cell is read.
	parenthetical = regexp.MustCompile(`\([^()]*\)`)
	// methodName is one entry of a class cell.
	methodName = regexp.MustCompile("^`([A-Za-z0-9]+)`$")
)

// documentedClasses reads the RPC table under the "### Billing" heading of the
// protos contract, by service and method name. methods lists the generated
// methods of each service, which a cell with "every RPC" stands for. It fails
// on anything that it does not understand, so that no table entry is skipped.
func documentedClasses(document string, methods map[string][]string) (map[string]map[string]RPCClass, error) {
	lines := strings.Split(document, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	heading := slices.Index(lines, "### Billing")
	if heading < 0 {
		return nil, errors.New(`no "### Billing" heading`)
	}
	section := lines[heading+1:]
	if end := slices.IndexFunc(section, func(line string) bool { return strings.HasPrefix(line, "#") }); end >= 0 {
		section = section[:end]
	}
	cells := func(line string) []string {
		parts := strings.Split(strings.Trim(line, "|"), "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}
	header := slices.IndexFunc(section, func(line string) bool {
		c := cells(line)
		return len(c) == 4 && c[0] == "Service" && strings.HasPrefix(c[1], "Class A") &&
			strings.HasPrefix(c[2], "Class B") && c[3] == "Not billed"
	})
	if header < 0 || len(section) < header+2 {
		return nil, errors.New("no RPC classification table with the columns Service, Class A, Class B and Not billed")
	}
	columns := []RPCClass{RPCClassA, RPCClassB, RPCClassNotBilled}
	out := map[string]map[string]RPCClass{}
	// The line after the header separates it from the rows.
	for _, line := range section[header+2:] {
		if !strings.HasPrefix(line, "|") {
			break
		}
		row := cells(line)
		if len(row) != 1+len(columns) {
			return nil, fmt.Errorf("the row %q does not have %d cells", line, 1+len(columns))
		}
		service := strings.Trim(row[0], "`")
		if _, ok := out[service]; ok {
			return nil, fmt.Errorf("%s has two rows", service)
		}
		out[service] = map[string]RPCClass{}
		for i, class := range columns {
			cell := row[i+1]
			for parenthetical.MatchString(cell) {
				cell = parenthetical.ReplaceAllString(cell, "")
			}
			cell = strings.TrimSpace(cell)
			var names []string
			switch cell {
			case "":
			case "every RPC":
				if len(methods[service]) == 0 {
					return nil, fmt.Errorf("the table says every RPC of %s, which no generated service has", service)
				}
				names = methods[service]
			default:
				for _, entry := range strings.Split(cell, ",") {
					match := methodName.FindStringSubmatch(strings.TrimSpace(entry))
					if match == nil {
						return nil, fmt.Errorf("the %s cell of %s has %q, which is not a method name in backticks", class, service, strings.TrimSpace(entry))
					}
					names = append(names, match[1])
				}
			}
			for _, name := range names {
				if _, ok := out[service][name]; ok {
					return nil, fmt.Errorf("%s.%s is listed twice", service, name)
				}
				out[service][name] = class
			}
		}
	}
	return out, nil
}

// documentationProblems compares the published table with the expected table
// in both directions.
func documentationProblems(documented, want map[string]map[string]RPCClass) []string {
	var problems []string
	for service, methods := range want {
		for method, expected := range methods {
			got, ok := documented[service][method]
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s.%s is missing from the contract table", service, method))
			case got != expected:
				problems = append(problems, fmt.Sprintf("%s.%s is %v in the contract table, wantClasses says %v", service, method, got, expected))
			}
		}
	}
	for service, methods := range documented {
		for method := range methods {
			if _, ok := want[service][method]; !ok {
				problems = append(problems, fmt.Sprintf("the contract table lists %s.%s, which wantClasses does not have", service, method))
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// TestClassifyPublishedTable fails when the RPC table of the protos contract
// and wantClasses differ. TestClassifyEveryGeneratedProcedure keeps wantClasses
// equal to the generated procedures.
func TestClassifyPublishedTable(t *testing.T) {
	t.Parallel()
	document, err := os.ReadFile(protosContract)
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string][]string{}
	for _, names := range generatedProcedures(t) {
		methods[names[0]] = append(methods[names[0]], names[1])
	}
	documented, err := documentedClasses(string(document), methods)
	if err != nil {
		t.Fatalf("%s: %v", protosContract, err)
	}
	for _, problem := range documentationProblems(documented, wantClasses) {
		t.Errorf("%s#billing: %s", protosContract, problem)
	}
}

// TestClassifyPublishedTableControls checks the comparison with synthetic
// documents that match, omit a procedure or change a class.
func TestClassifyPublishedTableControls(t *testing.T) {
	t.Parallel()
	const (
		exampleRow = "| `ExampleService` | `Create` (each call, also each `Create` chunk) | `Get` | |\n"
		guestRow   = "| `GuestService` | | | every RPC (never reaches the control plane) |\n"
	)
	document := func(rows string) string {
		return "### Billing\n\nClassification:\n\n" +
			"| Service | Class A ($4.50) | Class B ($0.36) | Not billed |\n| --- | --- | --- | --- |\n" +
			rows + "\n- A note.\n\n### Next\n"
	}
	methods := map[string][]string{"ExampleService": {"Create", "Get"}, "GuestService": {"Ping"}}
	want := map[string]map[string]RPCClass{
		"ExampleService": {"Create": RPCClassA, "Get": RPCClassB},
		"GuestService":   {"Ping": RPCClassNotBilled},
	}
	for _, tc := range []struct {
		name     string
		rows     string
		problems []string
	}{
		{name: "matching table", rows: exampleRow + guestRow},
		{
			name:     "omitted procedure",
			rows:     "| `ExampleService` | `Create` | | |\n" + guestRow,
			problems: []string{"ExampleService.Get is missing from the contract table"},
		},
		{
			name:     "omitted service row",
			rows:     exampleRow,
			problems: []string{"GuestService.Ping is missing from the contract table"},
		},
		{
			name:     "changed class",
			rows:     "| `ExampleService` | `Create`, `Get` | | |\n" + guestRow,
			problems: []string{"ExampleService.Get is class_a in the contract table, wantClasses says class_b"},
		},
		{
			name:     "unknown procedure",
			rows:     exampleRow + guestRow + "| `OtherService` | `Delete` | | |\n",
			problems: []string{"the contract table lists OtherService.Delete, which wantClasses does not have"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			documented, err := documentedClasses(document(tc.rows), methods)
			if err != nil {
				t.Fatal(err)
			}
			if got := documentationProblems(documented, want); !slices.Equal(got, tc.problems) {
				t.Errorf("problems = %q, want %q", got, tc.problems)
			}
		})
	}
	for name, unreadable := range map[string]string{
		"no table":              "### Billing\n\nNo table.\n",
		"prose in a class cell": document("| `ExampleService` | `Create` and `Get` | | |\n"),
		"procedure twice":       document("| `ExampleService` | `Create` | `Create` | |\n"),
		"service twice":         document(exampleRow + exampleRow),
		"every RPC of unknown":  document("| `OtherService` | | | every RPC |\n"),
		"missing cell":          document("| `ExampleService` | `Create` |\n"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if documented, err := documentedClasses(unreadable, methods); err == nil {
				t.Errorf("read %v, want an error", documented)
			}
		})
	}
}

func TestRPCClassMeter(t *testing.T) {
	t.Parallel()
	if m, ok := RPCClassA.Meter(); !ok || m != classA {
		t.Errorf("class A meter = %v %v", m, ok)
	}
	if m, ok := RPCClassB.Meter(); !ok || m != classB {
		t.Errorf("class B meter = %v %v", m, ok)
	}
	for _, k := range []RPCClass{RPCClassNotBilled, RPCClassUnclassified} {
		if _, ok := k.Meter(); ok {
			t.Errorf("%v has a meter", k)
		}
	}
	if ClassifyRPC("/delino.ownsand.v1.SandboxService/Unknown") != RPCClassUnclassified {
		t.Error("an unknown procedure is classified")
	}
}
