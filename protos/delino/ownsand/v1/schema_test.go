// SPDX-License-Identifier: Apache-2.0

package ownsandv1_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const packageName = "delino.ownsand.v1"

// Every DataFrameKind value except UNSPECIFIED names exactly one payload
// field of DataFrame, and every payload field has a kind. Components map
// kinds to payloads by this naming rule.
func TestDataFrameKindsMatchPayloadFields(t *testing.T) {
	t.Parallel()
	frame := (&ownsandv1.DataFrame{}).ProtoReflect().Descriptor()
	payload := frame.Oneofs().ByName("payload")
	if payload == nil {
		t.Fatal("DataFrame has no payload oneof")
	}
	fields := map[string]bool{}
	for i := 0; i < payload.Fields().Len(); i++ {
		fields[string(payload.Fields().Get(i).Name())] = true
	}
	kinds := ownsandv1.DataFrameKind(0).Descriptor().Values()
	for i := 0; i < kinds.Len(); i++ {
		value := kinds.Get(i)
		if value.Number() == 0 {
			continue
		}
		name := strings.ToLower(strings.TrimPrefix(string(value.Name()), "DATA_FRAME_KIND_"))
		if !fields[name] {
			t.Errorf("DataFrameKind %s has no payload field %q", value.Name(), name)
		}
		delete(fields, name)
	}
	for name := range fields {
		t.Errorf("payload field %q has no DataFrameKind", name)
	}
}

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

// ErrorCode values equal the Connect error codes, so components can convert
// without a table.
func TestErrorCodeNumbersMatchConnect(t *testing.T) {
	t.Parallel()
	codes := []connect.Code{
		connect.CodeCanceled,
		connect.CodeUnknown,
		connect.CodeInvalidArgument,
		connect.CodeDeadlineExceeded,
		connect.CodeNotFound,
		connect.CodeAlreadyExists,
		connect.CodePermissionDenied,
		connect.CodeResourceExhausted,
		connect.CodeFailedPrecondition,
		connect.CodeAborted,
		connect.CodeOutOfRange,
		connect.CodeUnimplemented,
		connect.CodeInternal,
		connect.CodeUnavailable,
		connect.CodeDataLoss,
		connect.CodeUnauthenticated,
	}
	want := make(map[protoreflect.Name]protoreflect.EnumNumber, len(codes))
	for _, code := range codes {
		name := protoreflect.Name("ERROR_CODE_" + strings.ToUpper(code.String()))
		want[name] = protoreflect.EnumNumber(code)
	}
	values := ownsandv1.ErrorCode(0).Descriptor().Values()
	for i := 0; i < values.Len(); i++ {
		value := values.Get(i)
		if value.Number() == 0 {
			continue
		}
		number, ok := want[value.Name()]
		if !ok {
			t.Errorf("unexpected %s = %d: no matching Connect code", value.Name(), value.Number())
			continue
		}
		if value.Number() != number {
			t.Errorf("%s = %d, want Connect code %d", value.Name(), value.Number(), number)
		}
		delete(want, value.Name())
	}
	for name, number := range want {
		t.Errorf("missing %s = %d for Connect code", name, number)
	}
}

// The contract lists the audit actions of the control plane audit table.
func TestAuditActionsMatchContract(t *testing.T) {
	t.Parallel()
	want := []string{
		"ORGANIZATION_CREATED", "ORGANIZATION_DELETED", "OWNERSHIP_TRANSFERRED",
		"INVITATION_CREATED", "INVITATION_REVOKED", "MEMBER_JOINED",
		"MEMBER_ROLE_CHANGED", "MEMBER_REMOVED", "ENROLLMENT_TOKEN_CREATED",
		"ENROLLMENT_TOKEN_REVOKED", "DEVICE_ENROLLED", "DEVICE_LIMITS_CHANGED",
		"DEVICE_REMOVED", "AGENT_VERSION_POLICY_CHANGED", "API_KEY_CREATED",
		"API_KEY_REVOKED", "SANDBOX_CREATED", "SANDBOX_DELETED",
	}
	values := ownsandv1.AuditAction(0).Descriptor().Values()
	if values.Len() != len(want)+1 {
		t.Fatalf("AuditAction has %d values, want %d", values.Len(), len(want)+1)
	}
	for _, name := range want {
		if values.ByName(protoreflect.Name("AUDIT_ACTION_"+name)) == nil {
			t.Errorf("AuditAction has no value %s", name)
		}
	}
}

// The billing reasons are the three reasons of the protos contract. Clients
// treat every value as terminal, so a new value needs a contract change.
func TestBillingReasonsMatchContract(t *testing.T) {
	t.Parallel()
	want := []string{"ACCOUNT_REQUIRED", "BLOCKED", "SUSPENDED"}
	values := ownsandv1.BillingReason(0).Descriptor().Values()
	if values.Len() != len(want)+1 {
		t.Fatalf("BillingReason has %d values, want %d", values.Len(), len(want)+1)
	}
	for _, name := range want {
		if values.ByName(protoreflect.Name("BILLING_REASON_"+name)) == nil {
			t.Errorf("BillingReason has no value %s", name)
		}
	}
}

// Every BillingMeter value has exactly one Delino Accounts Meter value of
// OwnSand with the same name, and the reverse, so that the control plane
// maps meters by name when it reports usage.
func TestBillingMetersMatchAccountsMeters(t *testing.T) {
	t.Parallel()
	accounts := map[string]bool{}
	accountsValues := accountsv1.Meter(0).Descriptor().Values()
	for i := 0; i < accountsValues.Len(); i++ {
		name := string(accountsValues.Get(i).Name())
		if meter, ok := strings.CutPrefix(name, "METER_OWNSAND_"); ok {
			accounts[meter] = true
		}
	}
	values := ownsandv1.BillingMeter(0).Descriptor().Values()
	for i := 0; i < values.Len(); i++ {
		value := values.Get(i)
		if value.Number() == 0 {
			continue
		}
		meter := strings.TrimPrefix(string(value.Name()), "BILLING_METER_")
		if !accounts[meter] {
			t.Errorf("BillingMeter %s has no accounts Meter METER_OWNSAND_%s", value.Name(), meter)
		}
		delete(accounts, meter)
	}
	for meter := range accounts {
		t.Errorf("accounts Meter METER_OWNSAND_%s has no BillingMeter", meter)
	}
}

// Money fields follow the billing contract: a signed 64-bit micro-USD value
// whose name ends with `_usd_micros`.
func TestMoneyFieldsAreInt64UsdMicros(t *testing.T) {
	t.Parallel()
	protoregistry.GlobalTypes.RangeMessages(func(message protoreflect.MessageType) bool {
		descriptor := message.Descriptor()
		if descriptor.ParentFile().Package() != packageName {
			return true
		}
		fields := descriptor.Fields()
		for i := 0; i < fields.Len(); i++ {
			field := fields.Get(i)
			name := string(field.Name())
			if !strings.Contains(name, "usd") {
				continue
			}
			if !strings.HasSuffix(name, "_usd_micros") {
				t.Errorf("field %s mentions usd but does not end with _usd_micros", field.FullName())
			}
			if field.Kind() != protoreflect.Int64Kind || field.IsList() || field.IsMap() {
				t.Errorf("money field %s is not a singular int64", field.FullName())
			}
		}
		return true
	})
}

func TestRemovedDeviceAndAgentFieldsStayReserved(t *testing.T) {
	t.Parallel()
	for _, field := range []struct {
		message protoreflect.ProtoMessage
		number  protoreflect.FieldNumber
		name    protoreflect.Name
	}{
		{&ownsandv1.DeviceAllocation{}, 1, "vcpu_count"},
		{&ownsandv1.Device{}, 11, "effective_vcpu_limit"},
		{&ownsandv1.DeviceCapabilities{}, 10, "optional_max_ttl_supported"},
		{&ownsandv1.AgentEnvelope{}, 4, "state_report"},
	} {
		d := field.message.ProtoReflect().Descriptor()
		if !d.ReservedRanges().Has(field.number) || !d.ReservedNames().Has(field.name) {
			t.Errorf("%s must reserve %s and tag %d", d.FullName(), field.name, field.number)
		}
	}
	service := ownsandv1.File_delino_ownsand_v1_device_proto.Services().ByName("DeviceService")
	if service == nil || service.Methods().ByName("ReplaceDeviceLimits") == nil || service.Methods().ByName("UpdateDeviceLimits") != nil {
		t.Error("DeviceService must expose only ReplaceDeviceLimits for limit changes")
	}
}
