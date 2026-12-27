// SPDX-License-Identifier: Apache-2.0
import { fromJsonString } from "@bufbuild/protobuf";
import { CreateSandboxRequestSchema } from "@delino/ownsand-protos/v1/sandbox_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const SANDBOXES = "/orgs/0193a000-0000-7000-8000-000000000001/sandboxes";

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

describe("sandbox create integer drafts", () => {
  const fields = [
    {
      label: "vCPUs",
      key: "vcpuCount",
      error: "Enter a whole number of vCPUs from 1 to 2147483647.",
    },
    {
      label: "Disk (GiB)",
      key: "diskGib",
      error: "Enter a whole number of GiB from 1 to 8589934591.",
    },
  ];
  const drafts = ["9".repeat(309), "."];
  for (const field of fields) {
    for (const draft of drafts) {
      for (const action of ["Enter", "Tab then Create"]) {
        testCreateForm(
          `keeps ${field.label} draft ${draft.slice(0, 5)} (${draft.length} chars) on ${action}`,
          async ({ browser, screen, creates, attempts }) => {
            const dialog = screen.getByRole("dialog", "Create a sandbox");
            const input = dialog.getByLabel(field.label);
            const submit = async () => {
              if (action === "Enter") {
                await browser.keyboard.press("Enter");
              } else {
                await browser.keyboard.press("Tab");
                await dialog.getByRole("button", "Create").tap();
              }
            };

            await input.fill(draft);
            await submit();
            await expect(dialog.getByText(field.error)).toBeVisible();
            await expect(input).toHaveAttribute("aria-invalid", "true");
            await expect(input).toHaveValue(draft);
            expect(await attempts(), "CreateSandbox attempts").toBe(0);
            expect(await creates()).toEqual([]);

            await input.fill("2");
            await submit();
            await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
            const recorded = await creates();
            expect(recorded).toHaveLength(1);
            expect(await attempts(), "CreateSandbox attempts").toBe(1);
            const request = fromJsonString(
              CreateSandboxRequestSchema,
              recorded[0]!.request,
            );
            expect(Number(request.resources?.[field.key as "vcpuCount"])).toBe(
              2,
            );
          },
        );
      }
    }
  }
});

describe("sandbox create TTL integer drafts", () => {
  const fields = [
    {
      label: "Idle TTL (minutes)",
      error: "The idle TTL must not be longer than the maximum TTL.",
      negativeError: "Enter an idle TTL greater than zero.",
      fixed: "30",
      idleSeconds: 1800,
      maxSeconds: 86400,
    },
    {
      label: "Maximum TTL (hours)",
      error: "The maximum TTL cannot exceed 7 days (168 hours).",
      negativeError: "Enter a maximum TTL greater than zero.",
      fixed: "2",
      idleSeconds: 3600,
      maxSeconds: 7200,
    },
  ];
  const nines = "9".repeat(309);
  for (const field of fields) {
    for (const [draft, error] of [
      [nines, field.error],
      [`-${nines}`, field.negativeError],
    ] as const) {
      for (const action of ["Enter", "Tab then Create"]) {
        testCreateForm(
          `keeps ${field.label} draft ${draft.slice(0, 5)} (${draft.length} chars) on ${action}`,
          async ({ browser, screen, creates, attempts }) => {
            const dialog = screen.getByRole("dialog", "Create a sandbox");
            const input = dialog.getByLabel(field.label);
            const submit = async () => {
              if (action === "Enter") {
                await browser.keyboard.press("Enter");
              } else {
                await browser.keyboard.press("Tab");
                await dialog.getByRole("button", "Create").tap();
              }
            };

            await input.fill(draft);
            await submit();
            await expect(dialog.getByText(error)).toBeVisible();
            await expect(input).toHaveAttribute("aria-invalid", "true");
            await expect(input).toHaveValue(draft);
            expect(await attempts(), "CreateSandbox attempts").toBe(0);
            expect(await creates()).toEqual([]);

            await input.fill(field.fixed);
            await submit();
            await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
            const recorded = await creates();
            expect(recorded).toHaveLength(1);
            expect(await attempts(), "CreateSandbox attempts").toBe(1);
            const request = fromJsonString(
              CreateSandboxRequestSchema,
              recorded[0]!.request,
            );
            expect(Number(request.idleTtl?.seconds)).toBe(field.idleSeconds);
            expect(Number(request.maxTtl?.seconds)).toBe(field.maxSeconds);
          },
        );
      }
    }
  }
});

describe("sandbox create fractional TTLs", () => {
  for (const [idleDraft, maxDraft] of [
    ["1.5", "2.5"],
    ["0.03", "0.03"],
  ] as const) {
    for (const action of ["Enter", "Tab then Create"]) {
      testCreateForm(
        `keeps idle ${idleDraft} and maximum ${maxDraft} on ${action}`,
        async ({ app, browser, screen, creates, attempts }) => {
          const dialog = screen.getByRole("dialog", "Create a sandbox");
          const idle = dialog.getByLabel("Idle TTL (minutes)");
          const max = dialog.getByLabel("Maximum TTL (hours)");
          const submit = async () => {
            if (action === "Enter") {
              await browser.keyboard.press("Enter");
            } else {
              await browser.keyboard.press("Tab");
              await dialog.getByRole("button", "Create").tap();
            }
          };

          await idle.fill(idleDraft);
          await browser.keyboard.press("Tab");
          await expect(idle).toHaveValue(idleDraft);
          await max.fill(maxDraft);
          await submit();
          await expect(
            dialog.getByText(
              "Enter the idle TTL as a whole number of minutes.",
            ),
          ).toBeVisible();
          await expect(
            dialog.getByText(
              "Enter the maximum TTL as a whole number of hours.",
            ),
          ).toBeVisible();
          await expect(idle).toHaveAttribute("aria-invalid", "true");
          await expect(max).toHaveAttribute("aria-invalid", "true");
          await expect(idle).toHaveValue(idleDraft);
          await expect(max).toHaveValue(maxDraft);
          expect(await attempts(), "CreateSandbox attempts").toBe(0);
          expect(await creates()).toEqual([]);
          await app.screenshot(`sandbox-create-fractional-ttls-${idleDraft}`);

          await idle.fill("30");
          await max.fill("2");
          await submit();
          await expect(browser).toHaveURL(/\/sandboxes\/[0-9a-f-]+$/);
          const recorded = await creates();
          expect(recorded).toHaveLength(1);
          const request = fromJsonString(
            CreateSandboxRequestSchema,
            recorded[0]!.request,
          );
          expect(Number(request.idleTtl?.seconds)).toBe(1800);
          expect(Number(request.maxTtl?.seconds)).toBe(7200);
        },
      );
    }
  }
});

describe("sandbox create corrected values", () => {
  testCreateForm(
    "clears the message and the invalid state after a correction and blur",
    async ({ browser, screen, attempts }) => {
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const vcpus = dialog.getByLabel("vCPUs");
      const error = dialog.getByText("Enter at least 1 vCPU.");

      await vcpus.fill("0");
      await dialog.getByRole("button", "Create").tap();
      await expect(error).toBeVisible();
      await expect(vcpus).toHaveAttribute("aria-invalid", "true");

      await vcpus.fill("2");
      await browser.keyboard.press("Tab");
      await expect(error).not.toBeVisible();
      await expect(vcpus).not.toHaveAttribute("aria-invalid", "true");
      expect(await attempts(), "CreateSandbox attempts").toBe(0);
    },
  );
});

describe("sandbox create invalid submit focus", () => {
  for (const height of [568, 1000]) {
    testCreateForm(
      `focuses the first invalid field at 320x${height}`,
      async ({ browser, screen, attempts }) => {
        await browser.setViewport({ width: 320, height });
        const dialog = screen.getByRole("dialog", "Create a sandbox");
        const vcpus = dialog.getByLabel("vCPUs");
        const create = dialog.getByRole("button", "Create");

        await vcpus.fill("0");
        await create.scrollIntoView();
        await create.tap();
        await expect(vcpus).toBeFocused();
        // The label above the field and the message below it are visible too.
        await expect(dialog.getByText("vCPUs")).toBeInViewport();
        await expect(
          dialog.getByText("Enter at least 1 vCPU."),
        ).toBeInViewport();
        expect(await attempts(), "CreateSandbox attempts").toBe(0);
      },
    );
  }
});
