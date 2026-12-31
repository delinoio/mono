// SPDX-License-Identifier: Apache-2.0

package sandrunv1_test

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const packageName = "delino.sandrun.v1"

// Every enum of the package has a zero value named <ENUM>_UNSPECIFIED.
func TestEnumsHaveUnspecifiedZeroValue(t *testing.T) {
	t.Parallel()
	count := 0
	protoregistry.GlobalTypes.RangeEnums(func(enum protoreflect.EnumType) bool {
		descriptor := enum.Descriptor()
		if descriptor.ParentFile().Package() != packageName {
			return true
		}
		count++
		zero := descriptor.Values().ByNumber(0)
		if zero == nil || !strings.HasSuffix(string(zero.Name()), "_UNSPECIFIED") {
			t.Errorf("enum %s has no _UNSPECIFIED zero value", descriptor.FullName())
		}
		return true
	})
	if count == 0 {
		t.Fatal("no enums registered for the package")
	}
}

// services returns every service of the package.
func services(t *testing.T) []protoreflect.ServiceDescriptor {
	t.Helper()
	var out []protoreflect.ServiceDescriptor
	protoregistry.GlobalFiles.RangeFilesByPackage(packageName, func(file protoreflect.FileDescriptor) bool {
		for i := 0; i < file.Services().Len(); i++ {
			out = append(out, file.Services().Get(i))
		}
		return true
	})
	if len(out) == 0 {
		t.Fatal("no services registered for the package")
	}
	return out
}

// Every public RPC is unary or server-streaming, so browser clients can call
// it.
func TestRPCsAreUnaryOrServerStreaming(t *testing.T) {
	t.Parallel()
	for _, service := range services(t) {
		for i := 0; i < service.Methods().Len(); i++ {
			method := service.Methods().Get(i)
			if method.IsStreamingClient() {
				t.Errorf("%s is client-streaming", method.FullName())
			}
		}
	}
}

// secretFieldNames are the request field names that carry credentials or
// one-time secrets.
var secretFieldNames = map[string]bool{
	"ownsand_api_key":         true,
	"environment_key":         true,
	"service_account_api_key": true,
	"webhook_secret":          true,
	"api_token":               true,
	"outpost_token":           true,
	"secret":                  true,
	"invitation_secret":       true,
	"code":                    true,
}

func carriesCredential(field protoreflect.FieldDescriptor) bool {
	if field.Name() == "api_key" {
		return field.Kind() == protoreflect.StringKind
	}
	return secretFieldNames[string(field.Name())]
}

// allowedResponseSecrets are the only response fields that carry a secret:
// the personal API key secret and the invitation secret, returned once.
var allowedResponseSecrets = map[protoreflect.FullName]bool{
	"delino.sandrun.v1.CreateApiKeyResponse.secret":                true,
	"delino.sandrun.v1.CreateInvitationResponse.invitation_secret": true,
}

func isProhibitedResponseField(field protoreflect.FieldDescriptor) bool {
	return carriesCredential(field) && !allowedResponseSecrets[field.FullName()]
}

func TestResponseFieldCredentialClassification(t *testing.T) {
	t.Parallel()
	// A synthetic message exercises prohibited string fields without exposing
	// any of them in the public schema.
	credentials := &descriptorpb.DescriptorProto{Name: proto.String("Credentials")}
	for i, name := range []string{"api_key", "environment_key", "webhook_secret"} {
		credentials.Field = append(credentials.Field, &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(int32(i + 1)), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		})
	}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("credentials.proto"), Syntax: proto.String("proto3"), MessageType: []*descriptorpb.DescriptorProto{credentials},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := file.Messages().Get(0)
	createAPIKey := (&sandrunv1.CreateApiKeyResponse{}).ProtoReflect().Descriptor()
	revokeAPIKey := (&sandrunv1.RevokeApiKeyResponse{}).ProtoReflect().Descriptor()
	createInvitation := (&sandrunv1.CreateInvitationResponse{}).ProtoReflect().Descriptor()

	if got := len(allowedResponseSecrets); got != 2 {
		t.Errorf("response secret exception count = %d, want 2", got)
	}
	for _, test := range []struct {
		message        protoreflect.MessageDescriptor
		fieldName      protoreflect.Name
		wantCredential bool
		wantException  bool
	}{
		{fixture, "api_key", true, false},
		{fixture, "environment_key", true, false},
		{fixture, "webhook_secret", true, false},
		{createAPIKey, "api_key", false, false},
		{revokeAPIKey, "api_key", false, false},
		{createAPIKey, "secret", true, true},
		{createInvitation, "invitation_secret", true, true},
	} {
		t.Run(fmt.Sprintf("%s.%s", test.message.Name(), test.fieldName), func(t *testing.T) {
			field := test.message.Fields().ByName(test.fieldName)
			if field == nil {
				t.Fatalf("missing field %s.%s", test.message.FullName(), test.fieldName)
			}
			if got := carriesCredential(field); got != test.wantCredential {
				t.Errorf("%s (%s) carries a credential = %t, want %t", field.FullName(), field.Kind(), got, test.wantCredential)
			}
			if got := allowedResponseSecrets[field.FullName()]; got != test.wantException {
				t.Errorf("%s is a one-time secret exception = %t, want %t", field.FullName(), got, test.wantException)
			}
			wantProhibited := test.wantCredential && !test.wantException
			if got := isProhibitedResponseField(field); got != wantProhibited {
				t.Errorf("%s is prohibited in responses = %t, want %t", field.FullName(), got, wantProhibited)
			}
		})
	}
}

// No response message, or message reachable from one, carries a credential
// field, except the documented one-time secrets.
func TestResponsesCarryNoCredentials(t *testing.T) {
	t.Parallel()
	seen := map[protoreflect.FullName]bool{}
	var walk func(protoreflect.MessageDescriptor)
	walk = func(message protoreflect.MessageDescriptor) {
		if seen[message.FullName()] || message.ParentFile().Package() != packageName {
			return
		}
		seen[message.FullName()] = true
		for i := 0; i < message.Fields().Len(); i++ {
			field := message.Fields().Get(i)
			if isProhibitedResponseField(field) {
				t.Errorf("response field %s carries a credential", field.FullName())
			}
			if field.Message() != nil {
				walk(field.Message())
			}
		}
	}
	for _, service := range services(t) {
		for i := 0; i < service.Methods().Len(); i++ {
			walk(service.Methods().Get(i).Output())
		}
	}
}

// Every RPC except the three documented ones takes a singular string organization_id.
func TestRPCsTakeOrganizationID(t *testing.T) {
	t.Parallel()
	for _, service := range services(t) {
		for i := 0; i < service.Methods().Len(); i++ {
			if err := validateRPCOrganizationID(service.Methods().Get(i)); err != nil {
				t.Error(err)
			}
		}
	}
}

func validateRPCOrganizationID(method protoreflect.MethodDescriptor) error {
	name := method.FullName()
	field := method.Input().Fields().ByName("organization_id")
	switch name {
	case "delino.sandrun.v1.OrganizationService.CreateOrganization",
		"delino.sandrun.v1.OrganizationService.ListOrganizations",
		"delino.sandrun.v1.MemberService.AcceptInvitation":
		if field != nil {
			return fmt.Errorf("%s: request must omit organization_id", name)
		}
		return nil
	}
	if field == nil {
		return fmt.Errorf("%s: request is missing organization_id", name)
	}
	if field.Kind() != protoreflect.StringKind || field.Cardinality() == protoreflect.Repeated {
		return fmt.Errorf("%s: organization_id must be a singular string (got %s %s)", name, field.Cardinality(), field.Kind())
	}
	return nil
}

func TestAgentIntegrationReservations(t *testing.T) {
	t.Parallel()
	if _, err := protoregistry.GlobalFiles.FindDescriptorByName(packageName + ".AgentIntegrationService"); err != protoregistry.NotFound {
		t.Errorf("lookup of removed AgentIntegrationService returned %v", err)
	}
	profile := (&sandrunv1.RunnerProfile{}).ProtoReflect().Descriptor()
	if !profile.ReservedRanges().Has(5) || !profile.ReservedNames().Has("agent_integration_id") {
		t.Error("RunnerProfile must reserve agent_integration_id and tag 5")
	}
	for _, value := range []struct {
		enum   protoreflect.Enum
		number protoreflect.EnumNumber
		name   protoreflect.Name
	}{
		{sandrunv1.WorkloadKind(0), 2, "WORKLOAD_KIND_AGENT_SESSION"},
		{sandrunv1.AuditTargetKind(0), 6, "AUDIT_TARGET_KIND_AGENT_INTEGRATION"},
		{sandrunv1.AuditAction(0), 14, "AUDIT_ACTION_AGENT_INTEGRATION_CREATED"},
		{sandrunv1.AuditAction(0), 15, "AUDIT_ACTION_AGENT_INTEGRATION_UPDATED"},
		{sandrunv1.AuditAction(0), 16, "AUDIT_ACTION_AGENT_INTEGRATION_CREDENTIALS_REPLACED"},
		{sandrunv1.AuditAction(0), 17, "AUDIT_ACTION_AGENT_INTEGRATION_DELETED"},
	} {
		d := value.enum.Descriptor()
		if !d.ReservedRanges().Has(value.number) || !d.ReservedNames().Has(value.name) {
			t.Errorf("%s must reserve %s and value %d", d.FullName(), value.name, value.number)
		}
	}
}
