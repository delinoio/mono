// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("sandbox create idempotency", () => {
  test("rejects invalid keys and replays UUID v7 keys across case variants", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/sandbox-idempotency.html");
    await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
    const timeMs = Date.UTC(2026, 0, 1);
    const create = (key: string | null) =>
      browser.evaluate(
        ({ timeMs, key }) =>
          window.createSandboxForIdempotencyTest(timeMs, "ci", null, key),
        { timeMs, key },
      );

    const initialIds = await browser.evaluate(() => window.listSandboxIds());
    expect(await create(null)).toEqual({
      code: Code.InvalidArgument,
      message: "invalid idempotency_key: is required",
    });
    for (const key of [
      "malformed",
      "0193a000-0000-4000-8000-0000000000f1",
      "0193a000-0000-7000-7000-0000000000f1",
    ]) {
      expect(await create(key)).toEqual({
        code: Code.InvalidArgument,
        message: "invalid idempotency_key: must be a canonical UUID v7",
      });
    }
    expect(await browser.evaluate(() => window.listSandboxIds())).toEqual(
      initialIds,
    );

    const key = "0193a000-0000-7000-8000-0000000000f1";
    const first = await create(key);
    assert("id" in first, "The initial create did not return a sandbox");
    expect(await create(key)).toEqual(first);
    expect(await create(key.toUpperCase())).toEqual(first);
    const finalIds = await browser.evaluate(() => window.listSandboxIds());
    expect(finalIds.filter((id) => !initialIds.includes(id))).toEqual([
      first.id,
    ]);
    expect(finalIds).toHaveLength(initialIds.length + 1);
  });

  test("reuses a key after 24 hours even when the first reuse fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/sandbox-idempotency.html");
    await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
    const start = Date.UTC(2026, 0, 1);
    const expiry = start + 24 * 60 * 60 * 1000;
    const create = (
      timeMs: number,
      team: string,
      deviceId: string | null = null,
    ) =>
      browser.evaluate(
        ({ timeMs, team, deviceId }) =>
          window.createSandboxForIdempotencyTest(timeMs, team, deviceId),
        { timeMs, team, deviceId },
      );

    const first = await create(start, "ci");
    assert("id" in first, "The initial create did not return a sandbox");
    expect(first.team).toBe("ci");
    expect(await create(expiry - 1, "ci")).toEqual(first);
    expect(await create(expiry - 1, "other")).toMatchObject({
      code: Code.AlreadyExists,
    });

    const unknownDevice = "0193a000-0000-7000-8000-0000000000f2";
    expect(await create(expiry, "other", unknownDevice)).toMatchObject({
      code: Code.NotFound,
    });
    const second = await create(expiry, "other");
    assert("id" in second, "The create after expiry did not return a sandbox");
    expect(second.team).toBe("other");
    expect(second.id).not.toBe(first.id);
    expect(await create(expiry, "other")).toEqual(second);
  });
});
