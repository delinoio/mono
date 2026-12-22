// SPDX-License-Identifier: Apache-2.0
import { readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import {
  create,
  createFileRegistry,
  type DescEnum,
  type DescFile,
} from "@bufbuild/protobuf";
import {
  FileDescriptorProtoSchema,
  FileDescriptorSetSchema,
} from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { file_delino_ownsand_v1_agent } from "@delino/ownsand-protos/v1/agent_pb";
import { file_delino_ownsand_v1_api_key } from "@delino/ownsand-protos/v1/api_key_pb";
import { file_delino_ownsand_v1_audit } from "@delino/ownsand-protos/v1/audit_pb";
import { file_delino_ownsand_v1_billing } from "@delino/ownsand-protos/v1/billing_pb";
import {
  ErrorCodeSchema,
  file_delino_ownsand_v1_common,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  DataFrameKind,
  DataFrameSchema,
  file_delino_ownsand_v1_data_frame,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import { file_delino_ownsand_v1_data_path } from "@delino/ownsand-protos/v1/data_path_pb";
import { file_delino_ownsand_v1_device } from "@delino/ownsand-protos/v1/device_pb";
import { file_delino_ownsand_v1_guest } from "@delino/ownsand-protos/v1/guest_pb";
import { file_delino_ownsand_v1_member } from "@delino/ownsand-protos/v1/member_pb";
import { file_delino_ownsand_v1_organization } from "@delino/ownsand-protos/v1/organization_pb";
import { file_delino_ownsand_v1_relay } from "@delino/ownsand-protos/v1/relay_pb";
import { file_delino_ownsand_v1_sandbox } from "@delino/ownsand-protos/v1/sandbox_pb";
import { file_delino_ownsand_v1_snapshot } from "@delino/ownsand-protos/v1/snapshot_pb";

const files: DescFile[] = [
  file_delino_ownsand_v1_agent,
  file_delino_ownsand_v1_api_key,
  file_delino_ownsand_v1_audit,
  file_delino_ownsand_v1_billing,
  file_delino_ownsand_v1_common,
  file_delino_ownsand_v1_data_frame,
  file_delino_ownsand_v1_data_path,
  file_delino_ownsand_v1_device,
  file_delino_ownsand_v1_guest,
  file_delino_ownsand_v1_member,
  file_delino_ownsand_v1_organization,
  file_delino_ownsand_v1_relay,
  file_delino_ownsand_v1_sandbox,
  file_delino_ownsand_v1_snapshot,
];

const protoDir = fileURLToPath(
  new URL("../../../protos/delino/ownsand/v1/", import.meta.url),
);

function enumsOf(file: DescFile): DescEnum[] {
  const out: DescEnum[] = [...file.enums];
  const visit = (messages: DescFile["messages"]) => {
    for (const m of messages) {
      out.push(...m.nestedEnums);
      visit(m.nestedMessages);
    }
  };
  visit(file.messages);
  return out;
}

// Converts a PascalCase enum name to UPPER_SNAKE_CASE, as the Buf
// ENUM_ZERO_VALUE_SUFFIX rule does: `DeviceClass` becomes `DEVICE_CLASS`.
function upperSnakeCase(name: string): string {
  return name
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1_$2")
    .toUpperCase();
}

// The zero value that the schema requires for an enum, derived from the
// declared enum name. It does not use `DescEnum.sharedPrefix`: Buf leaves
// that prefix undefined when stripping it from a member leaves a name that
// starts with a digit (`DEVICE_CLASS_3D`), which is a code generator
// abbreviation and not part of the schema naming rule.
function expectedZeroName(e: DescEnum): string {
  return `${upperSnakeCase(e.name)}_UNSPECIFIED`;
}

// Describes how the zero value of an enum differs from the naming rule, or
// returns undefined when the enum follows the rule.
function zeroValueProblem(e: DescEnum): string | undefined {
  const expected = expectedZeroName(e);
  const actual = e.values.find((v) => v.number === 0)?.name;
  if (actual === expected) {
    return undefined;
  }
  return `enum ${e.name}: zero value is ${actual ?? "missing"}, want ${expected}`;
}

// Builds the descriptor of `enum DeviceClass` with the given member names.
// The first member has the number 0.
function deviceClassEnum(memberNames: string[]): DescEnum {
  const file = create(FileDescriptorProtoSchema, {
    name: "synthetic.proto",
    package: "synthetic",
    syntax: "proto3",
    enumType: [
      {
        name: "DeviceClass",
        value: memberNames.map((name, number) => ({ name, number })),
      },
    ],
  });
  const registry = createFileRegistry(
    create(FileDescriptorSetSchema, { file: [file] }),
  );
  const found = registry.getEnum("synthetic.DeviceClass");
  if (!found) {
    throw new Error("synthetic DeviceClass enum is not registered");
  }
  return found;
}

describe("enum zero value naming rule", () => {
  test("converts PascalCase names to UPPER_SNAKE_CASE", () => {
    expect(upperSnakeCase("DeviceClass")).toBe("DEVICE_CLASS");
    expect(upperSnakeCase("HostOs")).toBe("HOST_OS");
    expect(upperSnakeCase("Arch")).toBe("ARCH");
    expect(upperSnakeCase("ApiKeyState")).toBe("API_KEY_STATE");
    expect(upperSnakeCase("HTTPMethod")).toBe("HTTP_METHOD");
  });

  test("a digit-leading member does not define the zero name", () => {
    const e = deviceClassEnum([
      "DEVICE_CLASS_UNSPECIFIED",
      "DEVICE_CLASS_3D",
      "DEVICE_CLASS_GRAPHICS",
    ]);
    // Documents the generator behavior that the check must not depend on.
    expect(e.sharedPrefix).toBeUndefined();
    expect(zeroValueProblem(e)).toBeUndefined();
  });

  test("a conventional member set accepts the prefixed zero name", () => {
    const e = deviceClassEnum([
      "DEVICE_CLASS_UNSPECIFIED",
      "DEVICE_CLASS_GRAPHICS",
      "DEVICE_CLASS_COMPUTE",
    ]);
    expect(e.sharedPrefix).toBe("device_class_");
    expect(zeroValueProblem(e)).toBeUndefined();
  });

  test("rejects a bare UNSPECIFIED zero name with a digit-leading member", () => {
    const e = deviceClassEnum([
      "UNSPECIFIED",
      "DEVICE_CLASS_3D",
      "DEVICE_CLASS_GRAPHICS",
    ]);
    expect(zeroValueProblem(e)).toBe(
      "enum DeviceClass: zero value is UNSPECIFIED, want DEVICE_CLASS_UNSPECIFIED",
    );
  });

  test("rejects a bare UNSPECIFIED zero name with conventional members", () => {
    const e = deviceClassEnum([
      "UNSPECIFIED",
      "DEVICE_CLASS_GRAPHICS",
      "DEVICE_CLASS_COMPUTE",
    ]);
    expect(zeroValueProblem(e)).toBe(
      "enum DeviceClass: zero value is UNSPECIFIED, want DEVICE_CLASS_UNSPECIFIED",
    );
  });
});

describe("generated TypeScript bindings", () => {
  test("cover every schema file of delino.ownsand.v1", () => {
    const fileNames = readdirSync(protoDir, { withFileTypes: true })
      .filter((entry) => entry.isFile())
      .map((entry) => entry.name)
      .sort();
    const prefix = "delino/ownsand/v1/";
    const expected = fileNames
      .filter((name) => name.endsWith(".proto"))
      .map((name) => prefix + name.slice(0, -".proto".length));
    const bindings = fileNames
      .filter((name) => name.endsWith("_pb.ts"))
      .map((name) => prefix + name.slice(0, -"_pb.ts".length));
    const registered = files.map((file) => file.name).sort();
    const duplicateDescriptors = [
      ...new Set(
        registered.filter((name, index) => registered.indexOf(name) !== index),
      ),
    ];

    expect({
      missingBindings: expected.filter((name) => !bindings.includes(name)),
      unexpectedBindings: bindings.filter((name) => !expected.includes(name)),
      missingDescriptors: expected.filter((name) => !registered.includes(name)),
      extraDescriptors: registered.filter((name) => !expected.includes(name)),
      duplicateDescriptors,
    }).toEqual({
      missingBindings: [],
      unexpectedBindings: [],
      missingDescriptors: [],
      extraDescriptors: [],
      duplicateDescriptors: [],
    });
  });

  test("every enum has the zero value <ENUM>_UNSPECIFIED", () => {
    const problems = files.flatMap((file) =>
      enumsOf(file).flatMap((e) => zeroValueProblem(e) ?? []),
    );
    expect(problems).toEqual([]);
  });

  test("each DataFrameKind names exactly one payload field", () => {
    const fields = DataFrameSchema.oneofs.find(
      (o) => o.name === "payload",
    )!.fields;
    const kinds = Object.values(DataFrameKind).filter(
      (v): v is number => typeof v === "number" && v !== 0,
    );
    expect(fields.map((f) => f.name.toUpperCase()).sort()).toEqual(
      kinds.map((k) => DataFrameKind[k]).sort(),
    );
  });

  test("ErrorCode values equal the Connect codes", () => {
    const actual = Object.fromEntries(
      ErrorCodeSchema.values
        .filter((value) => value.number !== 0)
        .map((value) => [value.name, value.number]),
    );
    const expected = Object.fromEntries(
      Object.entries<string | number>(Code)
        .filter(([, number]) => typeof number === "number" && number !== 0)
        .map(([name, number]) => [
          `ERROR_CODE_${name.replace(/([a-z])([A-Z])/g, "$1_$2").toUpperCase()}`,
          number,
        ]),
    );
    expect(actual).toEqual(expected);
  });
});
