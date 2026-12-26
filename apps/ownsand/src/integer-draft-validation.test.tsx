// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { createClient, type Transport } from "@connectrpc/connect";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { type DeviceLimitsInput } from "@delino/ownsand-protos/v1/common_pb";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const NINES_309 = "9".repeat(309);
/** A 310-digit integer with an ASCII space after every third digit. */
const SPACED_310 = "1234567890".repeat(31).replace(/.{3}(?=.)/g, "$& ");
/** Nonempty drafts that do not parse to a number. */
const UNPARSEABLE_DRAFTS = [NINES_309, "."];
const MAX_INT32 = "2147483647";
const MAX_DISK_GIB = "8589934591";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

async function type(input: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(input, { target: { value } });
  });
}

async function blur(input: HTMLElement) {
  await act(async () => {
    fireEvent.blur(input);
  });
}

async function pressEnter(input: HTMLElement) {
  await act(async () => {
    fireEvent.keyDown(input, { key: "Enter" });
  });
}

describe("sandbox create form integer drafts", () => {
  async function openForm() {
    const mock = createMockTransport();
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }),
      );
    });
    await settle(60);
    const dialog = await screen.findByRole("dialog", {
      name: "Create a sandbox",
    });
    return { dialog, requests };
  }

  async function create(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
  }

  const FIELDS = [
    { label: "vCPUs", max: MAX_INT32, rangeError: "from 1 to 2147483647" },
    {
      label: "Disk (GiB)",
      max: MAX_DISK_GIB,
      rangeError: "from 1 to 8589934591",
    },
  ];

  const TTL_FIELDS = [
    {
      label: "Idle TTL (minutes)",
      error: "The idle TTL must not be longer than the maximum TTL.",
      negativeError: "Enter an idle TTL greater than zero.",
      other: "Maximum TTL (hours)",
    },
    {
      label: "Maximum TTL (hours)",
      error: "The maximum TTL cannot exceed 7 days (168 hours).",
      negativeError: "Enter a maximum TTL greater than zero.",
      other: "Idle TTL (minutes)",
    },
  ];

  for (const field of TTL_FIELDS) {
    test(
      `keeps an overflowing ${field.label} draft, shows the error and sends nothing`,
      async () => {
        const { dialog, requests } = await openForm();
        const input = within(dialog).getByLabelText(
          field.label,
        ) as HTMLInputElement;
        for (const [draft, message] of [
          [NINES_309, field.error],
          [`-${NINES_309}`, field.negativeError],
          [SPACED_310, field.error],
          [`-${SPACED_310}`, field.negativeError],
        ] as const) {
          await type(input, draft);
          await pressEnter(input);
          await blur(input);
          expect(input.value).toBe(draft);
          await create(dialog);
          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(dialog.textContent).toContain(message);
          expect(requests).toHaveLength(0);
        }
        // Correcting the value sends exactly one request with both TTLs.
        await type(input, field.label.startsWith("Idle") ? "30" : "2");
        await blur(input);
        await create(dialog);
        await waitFor(() => expect(requests).toHaveLength(1), WAIT);
        const sent = requests[0]!;
        expect(Number(sent.idleTtl?.seconds)).toBe(
          field.label.startsWith("Idle") ? 1800 : 3600,
        );
        expect(Number(sent.maxTtl?.seconds)).toBe(
          field.label.startsWith("Idle") ? 86400 : 7200,
        );
      },
      10 * WAIT.timeout + TEST_SETUP_MS,
    );
  }

  for (const field of FIELDS) {
    test(
      `keeps an unparseable ${field.label} draft, shows the error and sends nothing`,
      async () => {
        const { dialog, requests } = await openForm();
        const input = within(dialog).getByLabelText(
          field.label,
        ) as HTMLInputElement;
        for (const draft of UNPARSEABLE_DRAFTS) {
          await type(input, draft);
          await pressEnter(input);
          await blur(input);
          expect(input.value).toBe(draft);
          await create(dialog);
          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(dialog.textContent).toContain(field.rangeError);
          // Enter submits the form in a browser; the draft stays and nothing is sent.
          await act(async () => {
            fireEvent.submit(input.closest("form")!);
          });
          await settle(60);
          expect(requests).toHaveLength(0);
        }
        // Correcting the value sends exactly one request.
        await type(input, "2");
        await create(dialog);
        await waitFor(() => expect(requests).toHaveLength(1), WAIT);
        const sent = requests[0]!;
        const sentValue =
          field.label === "vCPUs"
            ? sent.resources?.vcpuCount
            : sent.resources?.diskGib;
        expect(Number(sentValue)).toBe(2);
      },
      10 * WAIT.timeout + TEST_SETUP_MS,
    );

    test(
      `${field.label} accepts its maximum, rejects one above and asks for a blank value`,
      async () => {
        const { dialog, requests } = await openForm();
        const input = within(dialog).getByLabelText(
          field.label,
        ) as HTMLInputElement;
        const above = String(BigInt(field.max) + 1n);
        await type(input, above);
        await blur(input);
        await create(dialog);
        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(dialog.textContent).toContain(field.rangeError);
        expect(requests).toHaveLength(0);
        await type(input, "");
        await blur(input);
        await create(dialog);
        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(requests).toHaveLength(0);
        await type(input, field.max);
        await blur(input);
        await create(dialog);
        await waitFor(() => expect(requests).toHaveLength(1), WAIT);
      },
      10 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

describe("device vCPU limit integer drafts", () => {
  async function recordingTransport() {
    const mock = createMockTransport();
    await createClient(DeviceService, mock).replaceDeviceLimits({
      organizationId: MOCK_IDS.acme,
      deviceId: MOCK_IDS.buildBox,
      limits: {
        vcpuCount: 16,
        memoryMib: 65536n,
        diskGib: 500n,
        vcpuOvercommitPercent: 150,
      },
    });
    const replaced: DeviceLimitsInput[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "ReplaceDeviceLimits") {
          replaced.push((rest[3] as { limits: DeviceLimitsInput }).limits);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, replaced };
  }

  const save = async () => {
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
    });
  };

  test(
    "keeps an unparseable vCPU draft, keeps the feedback and sends nothing",
    async () => {
      const { transport, replaced } = await recordingTransport();
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
        transport,
      });
      const input = (await screen.findByLabelText(
        "vCPU limit",
      )) as HTMLInputElement;
      await waitFor(() => expect(input.value).toBe("16"), WAIT);
      const message = "vCPU limit must be a whole number from 0 to 2147483647.";
      for (const draft of UNPARSEABLE_DRAFTS) {
        await type(input, draft);
        await pressEnter(input);
        await blur(input);
        expect(input.value).toBe(draft);
        await save();
        expect(input.value).toBe(draft);
        await waitFor(
          () => expect(input.getAttribute("aria-invalid")).toBe("true"),
          WAIT,
        );
        // The message shows on the field and in the toast.
        await waitFor(
          () => expect(screen.getAllByText(message).length).toBeGreaterThan(1),
          WAIT,
        );
        toast.dismiss();
      }
      expect(replaced).toHaveLength(0);
      await type(input, "8");
      await blur(input);
      await save();
      await waitFor(() => expect(replaced).toHaveLength(1), WAIT);
      expect(replaced[0]?.vcpuCount).toBe(8);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "accepts 2147483647, rejects 2147483648 and asks for a blank value",
    async () => {
      const { transport, replaced } = await recordingTransport();
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
        transport,
      });
      const input = (await screen.findByLabelText(
        "vCPU limit",
      )) as HTMLInputElement;
      await waitFor(() => expect(input.value).toBe("16"), WAIT);
      await type(input, "2147483648");
      await blur(input);
      await save();
      await waitFor(
        () => expect(input.getAttribute("aria-invalid")).toBe("true"),
        WAIT,
      );
      expect(replaced).toHaveLength(0);
      await type(input, "");
      await blur(input);
      await save();
      expect(replaced).toHaveLength(0);
      await type(input, MAX_INT32);
      await blur(input);
      await save();
      await waitFor(() => expect(replaced).toHaveLength(1), WAIT);
      expect(replaced[0]?.vcpuCount).toBe(2147483647);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );
});
