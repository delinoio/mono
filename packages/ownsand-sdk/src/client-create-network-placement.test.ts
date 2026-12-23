// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  Arch,
  BaseImage,
  HostOs,
  NetworkMode,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  PlacementSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { describe, expect, test } from "@rstest/core";
import type { CreateSandboxInput } from "./client.ts";
import { OwnSandValidationError } from "./errors.ts";
import { LostResponse } from "./testing/fake-api.ts";
import { SANDBOX, setup } from "./testing/harness.ts";

const HOUR = 3_600_000;
const DEVICE = "0190b5a0-0000-7000-8000-0000000000ab";
const validCreate = {
  source: { baseImage: BaseImage.LINUX },
  resources: { vcpuCount: 2, memoryMib: 2048, diskGib: 10 },
  idleTtl: HOUR,
  maxTtl: 2 * HOUR,
};

// Runs one create whose first reply is lost when `loseFirstReply` is set, and
// returns what the request hook and the service saw.
async function createWith(
  extra: Partial<CreateSandboxInput>,
  { loseFirstReply = false } = {},
) {
  const h = setup();
  h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
    if (loseFirstReply && call.index === 0) {
      throw new LostResponse();
    }
    return { sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING } };
  });
  let hooks = 0;
  const error = await h.clock
    .run(
      h.client.createSandbox({
        ...validCreate,
        ...extra,
        onCreateRequest: () => {
          hooks++;
        },
      }),
    )
    .then(
      () => undefined,
      (reason: unknown) => reason,
    );
  return {
    error,
    hooks,
    calls: h.api.calls.length,
    sent: h.api.callsOf("CreateSandbox").map((c) => c.request as any),
  };
}

async function expectRejected(
  extra: Partial<CreateSandboxInput>,
  field: string,
) {
  const result = await createWith(extra);
  expect(result.error).toBeInstanceOf(OwnSandValidationError);
  expect((result.error as OwnSandValidationError).field).toBe(field);
  expect(result.hooks).toBe(0);
  expect(result.calls).toBe(0);
}

describe("createSandbox network mode validation", () => {
  test.each([
    ["UNSPECIFIED", NetworkMode.UNSPECIFIED],
    ["an unknown number", 99 as NetworkMode],
    ["an enum name", "NONE" as unknown as NetworkMode],
  ])("rejects %s before the hook and the request", async (_name, network) => {
    await expectRejected({ network }, "network.mode");
  });

  test("leaves an omitted network absent", async () => {
    const { error, sent } = await createWith({});
    expect(error).toBeUndefined();
    expect(sent[0].network).toBeUndefined();
  });

  test.each([
    ["OUTBOUND", NetworkMode.OUTBOUND],
    ["NONE", NetworkMode.NONE],
  ])("sends %s as given", async (_name, network) => {
    const { error, sent } = await createWith({ network });
    expect(error).toBeUndefined();
    expect(sent[0].network.mode).toBe(network);
  });
});

describe("createSandbox placement validation", () => {
  const invalid: [string, CreateSandboxInput["placement"], string][] = [
    ["a malformed device ID", { deviceId: "device-1" }, "placement.device_id"],
    ["an empty device ID", { deviceId: "" }, "placement.device_id"],
    [
      "a UUID v4 device ID",
      { deviceId: "0190b5a0-0000-4000-8000-0000000000ab" },
      "placement.device_id",
    ],
    [
      "an unspecified host OS",
      { hostOs: HostOs.UNSPECIFIED },
      "placement.host_os",
    ],
    ["an unspecified arch", { arch: Arch.UNSPECIFIED }, "placement.arch"],
  ];

  test.each(invalid)(
    "rejects %s before the hook and the request",
    async (_name, placement, field) => {
      await expectRejected({ placement }, field);
      await expectRejected(
        { placement: create(PlacementSchema, placement) },
        field,
      );
    },
  );

  test.each([
    ["lowercase", DEVICE],
    ["uppercase", DEVICE.toUpperCase()],
  ])("keeps valid filters with a %s device ID", async (_name, deviceId) => {
    const placement = { deviceId, hostOs: HostOs.LINUX, arch: Arch.ARM64 };
    const { error, sent } = await createWith(
      { placement },
      { loseFirstReply: true },
    );
    expect(error).toBeUndefined();
    expect(sent).toHaveLength(2);
    for (const request of sent) {
      expect(request.placement).toMatchObject(placement);
    }
  });

  test("keeps an empty placement empty and an omitted one absent", async () => {
    const empty = await createWith({ placement: {} });
    expect(empty.error).toBeUndefined();
    expect(empty.sent[0].placement).toBeDefined();
    expect(empty.sent[0].placement.deviceId).toBeUndefined();
    expect(empty.sent[0].placement.hostOs).toBeUndefined();
    expect(empty.sent[0].placement.arch).toBeUndefined();

    const omitted = await createWith({});
    expect(omitted.sent[0].placement).toBeUndefined();
  });
});
