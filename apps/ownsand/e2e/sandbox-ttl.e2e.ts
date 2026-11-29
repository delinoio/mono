// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { fromJsonString } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { CreateSandboxRequestSchema } from "@delino/ownsand-protos/v1/sandbox_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const SANDBOXES = "/orgs/0193a000-0000-7000-8000-000000000001/sandboxes";
const IDLE_TTL = "Idle TTL (minutes)";
const MAX_TTL = "Maximum TTL (hours)";

const testCreateForm = test.extend<{
  creates: () => Promise<{ request: string; sandboxId: string }[]>;
}>({
  creates: async ({ app, browser, screen }, use) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-create-response", "valid");
      return true;
    });
    await app.open(SANDBOXES);
    await screen.getByRole("button", "Create sandbox").tap();
    await use(() =>
      browser.evaluate(() =>
        JSON.parse(sessionStorage.getItem("ownsand-e2e-creates") ?? "[]"),
      ),
    );
  },
});

describe("sandbox create TTLs", () => {
  test("rejects an over-limit TTL and replays a corrected subsecond create", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/sandbox-idempotency.html");
    await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
    const start = 1_750_000_000_999;
    const sevenDaysNanos = 604_800_000_000_000;
    const list = () => browser.evaluate(() => window.listSandboxIds());
    const create = (clockMs: number, idleNanos: number, maxNanos: number) =>
      browser.evaluate(
        ({ clockMs, idleNanos, maxNanos }) =>
          window.createSandboxWithTtls(clockMs, 0, idleNanos, maxNanos),
        { clockMs, idleNanos, maxNanos },
      );

    const before = await list();
    expect(await create(start, 500_000, sevenDaysNanos + 1)).toEqual({
      code: Code.InvalidArgument,
    });
    expect(await list()).toEqual(before);

    const first = await create(start, 500_000, 500_000_000);
    assert("id" in first, "The corrected create did not return a sandbox");
    expect(first.created).toBe("1750000000999000000");
    expect(first.idleOffset).toBe(500_000);
    expect(first.maxOffset).toBe(500_000_000);
    expect(await create(start + 1_000, 500_000, 500_000_000)).toEqual(first);
    expect(await list()).toEqual([...before, first.id]);
  });

  test("sets equal deadlines at the seven-day limit under an advancing clock", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/sandbox-idempotency.html");
    await expect(screen.getByText("Sandbox RPC fixture ready")).toBeVisible();
    const sevenDaysNanos = 604_800_000_000_000;
    const result = await browser.evaluate(
      (ttl) => window.createSandboxWithTtls(1_750_000_000_000, 1, ttl, ttl),
      sevenDaysNanos,
    );

    assert("id" in result, "The seven-day create did not return a sandbox");
    expect(result.idleOffset).toBe(sevenDaysNanos);
    expect(result.maxOffset).toBe(sevenDaysNanos);
  });

  testCreateForm(
    "creates a sandbox with the console form defaults",
    async ({ app, browser, screen, creates }) => {
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("button", "Create").tap();

      await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
      const [recordedCreate] = await creates();
      assert(recordedCreate, "The fixture did not record CreateSandbox");
      await expect(browser).toHaveURL(
        `${SANDBOXES}/${recordedCreate.sandboxId}`,
      );

      const { idleTtl, maxTtl } = fromJsonString(
        CreateSandboxRequestSchema,
        recordedCreate.request,
      );
      expect(idleTtl?.seconds, "Idle TTL seconds").toBe(3_600n);
      expect(idleTtl?.nanos, "Idle TTL nanoseconds").toBe(0);
      expect(maxTtl?.seconds, "Maximum TTL seconds").toBe(86_400n);
      expect(maxTtl?.nanos, "Maximum TTL nanoseconds").toBe(0);

      const detail = (term: string) =>
        browser.locator(`dt:text-is("${term}") + dd`);
      await expect(detail("Idle TTL")).toHaveText("1 h");
      await expect(detail("Maximum TTL")).toHaveText("1 d");
      for (const term of ["Idle deadline", "Maximum deadline"]) {
        const deadline = detail(term);
        await expect(deadline).toBeVisible();
        await expect(deadline).toHaveText(/\S/);
        await expect(deadline).not.toHaveText("—");
      }
      await app.screenshot("sandbox-created-with-default-ttls");
    },
  );

  const invalidTtls = [
    {
      label: IDLE_TTL,
      draft: "0",
      correction: "1",
      error: "Enter an idle TTL greater than zero.",
      idleSeconds: 60n,
      maxSeconds: 86_400n,
    },
    {
      label: MAX_TTL,
      draft: "0",
      correction: "1",
      error: "Enter a maximum TTL greater than zero.",
      idleSeconds: 3_600n,
      maxSeconds: 3_600n,
    },
    {
      label: MAX_TTL,
      draft: "169",
      correction: "168",
      error: "The maximum TTL is at most 7 days (168 hours).",
      idleSeconds: 3_600n,
      maxSeconds: 604_800n,
    },
  ];
  for (const ttl of invalidTtls) {
    for (const action of ["Enter", "Tab then Create"]) {
      testCreateForm(
        `validates ${ttl.label} of ${ttl.draft} on ${action}`,
        async ({ browser, screen, creates }) => {
          const dialog = screen.getByRole("dialog", "Create a sandbox");
          const field = dialog.getByLabel(ttl.label);
          const submit = async () => {
            if (action === "Enter") {
              await browser.keyboard.press("Enter");
            } else {
              await browser.keyboard.press("Tab");
              await dialog.getByRole("button", "Create").tap();
            }
          };

          await field.fill(ttl.draft);
          await submit();
          await expect(dialog.getByText(ttl.error)).toBeVisible();
          await expect(field).toHaveAttribute("aria-invalid", "true");
          await expect(field).toHaveValue(ttl.draft);
          await expect(dialog).toBeVisible();
          expect(await creates()).toEqual([]);

          await field.fill(ttl.correction);
          await submit();
          await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
          const recorded = await creates();
          expect(recorded).toHaveLength(1);
          const { idleTtl, maxTtl } = fromJsonString(
            CreateSandboxRequestSchema,
            recorded[0]!.request,
          );
          expect(idleTtl?.seconds).toBe(ttl.idleSeconds);
          expect(idleTtl?.nanos).toBe(0);
          expect(maxTtl?.seconds).toBe(ttl.maxSeconds);
          expect(maxTtl?.nanos).toBe(0);
        },
      );
    }
  }

  testCreateForm(
    "rejects an idle TTL longer than the maximum TTL",
    async ({ browser, screen, creates }) => {
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const idle = dialog.getByLabel(IDLE_TTL);
      await idle.fill("61");
      await dialog.getByLabel(MAX_TTL).fill("1");
      await browser.keyboard.press("Enter");

      await expect(
        dialog.getByText(
          "The idle TTL must not be longer than the maximum TTL.",
        ),
      ).toBeVisible();
      await expect(idle).toHaveAttribute("aria-invalid", "true");
      expect(await creates()).toEqual([]);
    },
  );
});

describe("sandbox create memory", () => {
  const cases = [
    { action: "Enter", correction: "1000", expectedMemory: 1_000n },
    { action: "Tab then Create", correction: "100", expectedMemory: 256n },
  ] as const;

  for (const { action, correction, expectedMemory } of cases) {
    testCreateForm(
      `rejects zero memory on ${action} and creates after correction`,
      async ({ app, browser, screen, creates }) => {
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const memory = dialog.getByLabel("Memory (MiB)");
        const submit = async () => {
          if (action === "Enter") {
            await browser.keyboard.press("Enter");
          } else {
            await browser.keyboard.press("Tab");
            await dialog.getByRole("button", "Create").tap();
          }
        };

        await memory.fill("0");
        await submit();
        await expect(
          dialog.getByText("Enter the memory in MiB."),
        ).toBeVisible();
        await expect(memory).toHaveAttribute("aria-invalid", "true");
        await expect(memory).toHaveValue("0");
        expect(await creates()).toEqual([]);
        await app.screenshot("sandbox-create-zero-memory-error");

        await memory.fill(correction);
        await submit();
        await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
        const recorded = await creates();
        expect(recorded).toHaveLength(1);
        const { resources } = fromJsonString(
          CreateSandboxRequestSchema,
          recorded[0]!.request,
        );
        expect(resources?.memoryMib).toBe(expectedMemory);
      },
    );
  }
});
