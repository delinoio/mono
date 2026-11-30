// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("mock device limits", () => {
  test("preserves the stored overcommit percentage when replacing capacities", async ({
    app,
    browser,
  }) => {
    await app.open("/device-limits.html");
    const read = () => browser.evaluate(() => window.deviceLimitsRpc.get());
    const replace = (
      options: Parameters<Window["deviceLimitsRpc"]["replace"]>[0],
    ) =>
      browser.evaluate(
        (options) => window.deviceLimitsRpc.replace(options),
        options,
      );

    expect(await read()).toMatchObject({
      limits: { vcpuCount: 16, vcpuOvercommitPercent: 150 },
      effectiveVcpuLimit: 24,
      effectiveVcpuLimitCount: "24",
    });

    const preserved = await replace({
      vcpuCount: 17,
      preserveVcpuOvercommit: true,
    });
    expect(preserved).toMatchObject({
      limits: {
        vcpuCount: 17,
        memoryMib: "32768",
        diskGib: "250",
        vcpuOvercommitPercent: 150,
      },
      effectiveVcpuLimit: 25,
      effectiveVcpuLimitCount: "25",
    });
    expect(await read()).toEqual(preserved);

    expect(
      await replace({
        vcpuCount: 18,
        vcpuOvercommitPercent: 175,
        preserveVcpuOvercommit: true,
      }),
    ).toEqual({ code: Code.InvalidArgument });
    expect(await read()).toEqual(preserved);

    const replaced = await replace({
      vcpuCount: 18,
      vcpuOvercommitPercent: 200,
      preserveVcpuOvercommit: false,
    });
    expect(replaced).toMatchObject({
      limits: { vcpuCount: 18, vcpuOvercommitPercent: 200 },
      effectiveVcpuLimit: 36,
      effectiveVcpuLimitCount: "36",
    });
    expect(await read()).toEqual(replaced);

    const removed = await browser.evaluate(() =>
      window.deviceLimitsRpc.remove(),
    );
    expect(
      await replace({ vcpuCount: 19, preserveVcpuOvercommit: true }),
    ).toEqual({
      code: Code.NotFound,
    });
    expect(await read()).toEqual(removed);
  });
});
