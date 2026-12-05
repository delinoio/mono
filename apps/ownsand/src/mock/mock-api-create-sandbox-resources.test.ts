// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { BaseImage } from "@delino/ownsand-protos/v1/common_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { MAX_DISK_GIB } from "../forms.ts";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const KEY = "0193a000-0000-7000-8000-00000000fb01";

describe("mock createSandbox resources", () => {
  const organizationId = MOCK_IDS.acme;
  const valid = { vcpuCount: 1, memoryMib: 1024n, diskGib: 10n };
  const request = (resources?: {
    vcpuCount: number;
    memoryMib: bigint;
    diskGib: bigint;
  }) => ({
    organizationId,
    idempotencyKey: KEY,
    source: {
      source: { case: "baseImage" as const, value: BaseImage.LINUX },
    },
    resources,
    idleTtl: { seconds: 600n },
    maxTtl: { seconds: 3600n },
  });

  const cases = [
    {
      name: "omitted resources",
      resources: undefined,
      message: "invalid resources: is required",
    },
    {
      name: "zero vCPUs",
      resources: { ...valid, vcpuCount: 0 },
      message: "invalid resources.vcpu_count: must be greater than zero",
    },
    {
      name: "negative vCPUs",
      resources: { ...valid, vcpuCount: -1 },
      message: "invalid resources.vcpu_count: must be greater than zero",
    },
    {
      name: "zero memory",
      resources: { ...valid, memoryMib: 0n },
      message: "invalid resources.memory_mib: must be greater than zero",
    },
    {
      name: "negative memory",
      resources: { ...valid, memoryMib: -1n },
      message: "invalid resources.memory_mib: must be greater than zero",
    },
    {
      name: "zero disk",
      resources: { ...valid, diskGib: 0n },
      message: "invalid resources.disk_gib: must be greater than zero",
    },
    {
      name: "negative disk",
      resources: { ...valid, diskGib: -1n },
      message: "invalid resources.disk_gib: must be greater than zero",
    },
    {
      name: "a disk above the supported bound",
      resources: { ...valid, diskGib: BigInt(MAX_DISK_GIB) + 1n },
      message: `invalid resources.disk_gib: must be at most ${MAX_DISK_GIB}`,
    },
  ];

  test.each(cases)(
    "rejects $name and leaves the state and key untouched",
    async ({ resources, message }) => {
      const client = createClient(SandboxService, createMockTransport());
      // List ended rows too: the default filter hides DELETED and FAILED
      // sandboxes, so a rejected create that retained one would go unnoticed.
      const before = await client.listSandboxes({
        organizationId,
        includeEnded: true,
      });
      const error = await client.createSandbox(request(resources)).then(
        () => undefined,
        (e: unknown) => ConnectError.from(e),
      );
      expect(error?.code).toBe(Code.InvalidArgument);
      expect(error?.rawMessage).toBe(message);
      const after = await client.listSandboxes({
        organizationId,
        includeEnded: true,
      });
      expect(after.sandboxes).toEqual(before.sandboxes);
      // The key was not reserved: a valid create under it succeeds.
      const created = await client.createSandbox(request(valid));
      expect(created.sandbox?.resources).toMatchObject(valid);
      const final = await client.listSandboxes({
        organizationId,
        includeEnded: true,
      });
      expect(final.sandboxes.length).toBe(before.sandboxes.length + 1);
    },
  );

  test("accepts the largest supported disk", async () => {
    const client = createClient(SandboxService, createMockTransport());
    const created = await client.createSandbox(
      request({ ...valid, diskGib: BigInt(MAX_DISK_GIB) }),
    );
    expect(created.sandbox?.resources?.diskGib).toBe(BigInt(MAX_DISK_GIB));
  });
});
