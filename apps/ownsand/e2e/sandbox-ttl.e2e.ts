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
  attempts: () => Promise<number>;
}>({
  attempts: async ({ browser, creates }, use) => {
    // Depend on creates so the fixture page is open before the first read.
    void creates;
    await use(() =>
      browser.evaluate(() =>
        Number(sessionStorage.getItem("ownsand-e2e-create-attempts") ?? "0"),
      ),
    );
  },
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

  testCreateForm(
    "creates a sandbox without a maximum TTL",
    async ({ app, browser, screen, creates }) => {
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      await dialog.getByRole("checkbox", "No maximum TTL").tap();
      await expect(dialog.getByLabel(MAX_TTL)).toBeDisabled();
      await app.screenshot("sandbox-create-without-maximum-ttl");
      await dialog.getByRole("button", "Create").tap();

      await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
      const [recordedCreate] = await creates();
      assert(recordedCreate, "The fixture did not record CreateSandbox");
      const { idleTtl, maxTtl } = fromJsonString(
        CreateSandboxRequestSchema,
        recordedCreate.request,
      );
      expect(idleTtl?.seconds, "Idle TTL seconds").toBe(3_600n);
      expect(maxTtl, "Maximum TTL").toBeUndefined();
      for (const term of ["Maximum TTL", "Maximum deadline"]) {
        await expect(browser.locator(`dt:text-is("${term}") + dd`)).toHaveText(
          "No limit",
        );
      }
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
        async ({ browser, screen, creates, attempts }) => {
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
          expect(await attempts(), "CreateSandbox attempts").toBe(0);
          expect(await creates()).toEqual([]);

          await field.fill(ttl.correction);
          await submit();
          await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
          const recorded = await creates();
          expect(recorded).toHaveLength(1);
          expect(await attempts(), "CreateSandbox attempts").toBe(1);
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
    async ({ browser, screen, creates, attempts }) => {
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
      expect(await attempts(), "CreateSandbox attempts").toBe(0);
      expect(await creates()).toEqual([]);
    },
  );
});

describe("sandbox create memory", () => {
  for (const entry of ["typed", "pasted"] as const) {
    testCreateForm(
      `rejects a ${entry} negative memory value without a request`,
      async ({ app, browser, screen, creates, attempts }) => {
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const memory = dialog.getByLabel("Memory (MiB)");
        if (entry === "typed") {
          await memory.focus();
          await browser.keyboard.press("ControlOrMeta+A");
          await browser.keyboard.type("-300");
        } else {
          // Fill inserts text without a paste event, so it cannot stand in
          // for a paste. Headless Chromium denies the clipboard API, so copy
          // the draft from a scratch field with the keyboard shortcut and
          // paste it into the memory field the same way. Record the paste
          // events of the page to prove that the field received one.
          await browser.evaluate(() => {
            const pastes: string[] = [];
            document.addEventListener(
              "paste",
              (event) =>
                pastes.push(event.clipboardData?.getData("text/plain") ?? ""),
              true,
            );
            (window as unknown as { ownsandPastes: string[] }).ownsandPastes =
              pastes;
            const scratch = document.createElement("input");
            scratch.id = "ownsand-e2e-clipboard-source";
            scratch.value = "-300";
            document.body.append(scratch);
            scratch.focus();
            scratch.select();
            return true;
          });
          await browser.keyboard.press("Control+C");
          await browser.evaluate(() => {
            document.getElementById("ownsand-e2e-clipboard-source")?.remove();
            return true;
          });
          await memory.focus();
          await browser.keyboard.press("Control+A");
          await browser.keyboard.press("Control+V");
          expect(
            await browser.evaluate(
              () =>
                (window as unknown as { ownsandPastes: string[] })
                  .ownsandPastes,
            ),
            "paste events before submit",
          ).toEqual(["-300"]);
        }
        await browser.keyboard.press("Enter");
        await expect(
          dialog.getByText("Enter the memory in MiB."),
        ).toBeVisible();
        await expect(memory).toHaveAttribute("aria-invalid", "true");
        await expect(memory).toHaveValue("-300");
        await expect(dialog).toBeVisible();
        expect(await attempts(), "CreateSandbox attempts").toBe(0);
        expect(await creates()).toEqual([]);
        await app.screenshot(`sandbox-create-${entry}-negative-memory`);
      },
    );
  }

  for (const action of ["Enter", "blur"] as const) {
    for (const draft of ["1", "255", "1000000000000257", "9007199254740991"]) {
      testCreateForm(
        `commits memory of ${draft} on ${action}`,
        async ({ app, browser, screen, creates }) => {
          const dialog = screen.getByRole("dialog", "Create a sandbox");
          const memory = dialog.getByLabel("Memory (MiB)");
          const expected = BigInt(draft) < 256n ? 256n : BigInt(draft);
          await memory.fill(draft);
          if (action === "Enter") {
            await browser.keyboard.press("Enter");
          } else {
            await browser.keyboard.press("Tab");
            await expect(memory).toHaveValue(expected.toLocaleString("en-US"));
            if (expected === 9007199254740991n) {
              await app.screenshot("sandbox-create-exact-maximum-memory");
            }
            await dialog.getByRole("button", "Create").tap();
          }
          await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
          const recorded = await creates();
          expect(recorded).toHaveLength(1);
          const { resources } = fromJsonString(
            CreateSandboxRequestSchema,
            recorded[0]!.request,
          );
          expect(resources?.memoryMib).toBe(expected);
        },
      );
    }

    for (const [label, draft] of [
      ["above the safe integer limit", "9007199254740992"],
      ["beyond the numeric parser range", "9".repeat(310)],
    ] as const) {
      testCreateForm(
        `rejects memory ${label} on ${action} and creates after correction`,
        async ({ app, browser, screen, creates, attempts }) => {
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
          await memory.fill("512");
          await browser.keyboard.press("Tab");
          await expect(memory).toHaveValue("512");
          await memory.fill(draft);
          await submit();
          await expect(dialog).toBeVisible();
          await expect(memory).toHaveValue(draft);
          await expect(memory).toHaveAttribute("aria-invalid", "true");
          await expect(
            dialog.getByText(
              "Enter a whole number of MiB from 1 to 9007199254740991.",
            ),
          ).toBeVisible();
          expect(await attempts(), "CreateSandbox attempts").toBe(0);
          expect(await creates()).toEqual([]);
          await app.screenshot(
            `sandbox-create-oversized-memory-${draft.length}`,
          );

          await memory.fill("1024");
          await submit();
          await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
          const recorded = await creates();
          expect(recorded).toHaveLength(1);
          expect(await attempts(), "CreateSandbox attempts").toBe(1);
          const { resources } = fromJsonString(
            CreateSandboxRequestSchema,
            recorded[0]!.request,
          );
          expect(resources?.memoryMib).toBe(1024n);
        },
      );
    }
  }

  testCreateForm(
    "steps memory by one or 256 MiB and stays within the bounds",
    async ({ browser, screen, creates, attempts }) => {
      const memory = screen
        .getByRole("dialog", "Create a sandbox")
        .getByLabel("Memory (MiB)");
      for (const [draft, key, expected] of [
        ["1000", "ArrowUp", "1,001"],
        ["1000", "Shift+ArrowUp", "1,256"],
        ["257", "ArrowDown", "256"],
        ["9007199254740990", "ArrowUp", "9,007,199,254,740,991"],
      ] as const) {
        await memory.fill(draft);
        await browser.keyboard.press(key);
        await expect(memory).toHaveValue(expected);
      }
      expect(await attempts(), "CreateSandbox attempts").toBe(0);
      expect(await creates()).toEqual([]);
    },
  );

  const cases = [
    { action: "Enter", correction: "1000", expectedMemory: 1_000n },
    { action: "Tab then Create", correction: "100", expectedMemory: 256n },
  ] as const;

  for (const { action, correction, expectedMemory } of cases) {
    testCreateForm(
      `rejects zero memory on ${action} and creates after correction`,
      async ({ app, browser, screen, creates, attempts }) => {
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
        expect(await attempts(), "CreateSandbox attempts").toBe(0);
        expect(await creates()).toEqual([]);
        await app.screenshot("sandbox-create-zero-memory-error");

        await memory.fill(correction);
        await submit();
        await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
        const recorded = await creates();
        expect(recorded).toHaveLength(1);
        expect(await attempts(), "CreateSandbox attempts").toBe(1);
        const { resources } = fromJsonString(
          CreateSandboxRequestSchema,
          recorded[0]!.request,
        );
        expect(resources?.memoryMib).toBe(expectedMemory);
      },
    );
  }
});
