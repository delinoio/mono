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

  const VCPU_REQUIRED = "Enter at least 1 vCPU.";
  const DISK_REQUIRED = "Enter the disk size in GiB.";
  const IDLE_TOO_LONG = "The idle TTL must not be longer than the maximum TTL.";

  function fields(dialog: HTMLElement) {
    const get = (label: string) =>
      within(dialog).getByLabelText(label) as HTMLInputElement;
    return {
      vcpu: get("vCPUs"),
      disk: get("Disk (GiB)"),
      idle: get("Idle TTL (minutes)"),
      max: get("Maximum TTL (hours)"),
    };
  }

  function expectInvalid(
    dialog: HTMLElement,
    input: HTMLInputElement,
    message: string,
  ) {
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(dialog.textContent).toContain(message);
  }

  function expectValid(
    dialog: HTMLElement,
    input: HTMLInputElement,
    message: string,
  ) {
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(dialog.textContent).not.toContain(message);
  }

  test(
    "clears the message of a corrected field without another submit",
    async () => {
      const { dialog, requests } = await openForm();
      const { vcpu, disk } = fields(dialog);
      // A kept `0` leaves the value at 2, so typing `2` changes no value.
      await type(vcpu, "0");
      await blur(vcpu);
      await type(disk, "0");
      await blur(disk);
      expectValid(dialog, vcpu, VCPU_REQUIRED);
      await create(dialog);
      expectInvalid(dialog, vcpu, VCPU_REQUIRED);
      expectInvalid(dialog, disk, DISK_REQUIRED);

      await type(vcpu, "2");
      await blur(vcpu);
      expectValid(dialog, vcpu, VCPU_REQUIRED);
      expectInvalid(dialog, disk, DISK_REQUIRED);

      // A field that had an error shows one again, with the current reason.
      await type(vcpu, "1.5");
      await blur(vcpu);
      expectInvalid(
        dialog,
        vcpu,
        "Enter a whole number of vCPUs from 1 to 2,147,483,647.",
      );
      await type(vcpu, "4");
      await type(disk, "30");
      expectValid(dialog, vcpu, "vCPUs from 1 to 2,147,483,647.");
      expectValid(dialog, disk, DISK_REQUIRED);
      expect(requests).toHaveLength(0);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "focuses the first invalid field of each rejected submit",
    async () => {
      const { dialog, requests } = await openForm();
      const { vcpu, disk, idle } = fields(dialog);
      const labelsInput = within(dialog).getByLabelText(
        "Labels",
      ) as HTMLTextAreaElement;

      await type(disk, "0");
      await type(labelsInput, "oops");
      await create(dialog);
      expect(document.activeElement).toBe(disk);

      // A later check of a corrected field leaves the focus where it is.
      await act(async () => {
        idle.focus();
      });
      await type(disk, "30");
      await blur(disk);
      expectValid(dialog, disk, DISK_REQUIRED);
      expect(document.activeElement).toBe(idle);

      // A submit with the same errors moves the focus again.
      await create(dialog);
      expect(document.activeElement).toBe(labelsInput);

      // The first field in the form wins, not the first one reported.
      await type(vcpu, "0");
      await type(idle, "0");
      await create(dialog);
      expect(document.activeElement).toBe(vcpu);
      expect(requests).toHaveLength(0);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps fractional TTLs and reports the whole units without a request",
    async () => {
      const { dialog, requests } = await openForm();
      const { idle, max } = fields(dialog);
      const idleError = "Enter the idle TTL as a whole number of minutes.";
      const maxError = "Enter the maximum TTL as a whole number of hours.";

      for (const [idleDraft, maxDraft] of [
        ["1.5", "2.5"],
        ["0.03", "0.03"],
      ] as const) {
        await type(idle, idleDraft);
        await blur(idle);
        await type(max, maxDraft);
        await pressEnter(max);
        await blur(max);
        expect(idle.value).toBe(idleDraft);
        expect(max.value).toBe(maxDraft);
        await create(dialog);
        expectInvalid(dialog, idle, idleError);
        expectInvalid(dialog, max, maxError);
        expect(idle.value).toBe(idleDraft);
        expect(max.value).toBe(maxDraft);
        expect(requests).toHaveLength(0);
      }

      await type(idle, "30");
      await blur(idle);
      await type(max, "2");
      await blur(max);
      expectValid(dialog, idle, idleError);
      expectValid(dialog, max, maxError);
      await create(dialog);
      expect(requests).toHaveLength(1);
      expect(requests[0]!.idleTtl?.seconds).toBe(1_800n);
      expect(requests[0]!.maxTtl?.seconds).toBe(7_200n);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keeps misplaced TTL digit separators and reports the whole units without a request",
    async () => {
      const { dialog, requests } = await openForm();
      const { idle, max } = fields(dialog);
      const idleError = "Enter the idle TTL as a whole number of minutes.";
      const maxError = "Enter the maximum TTL as a whole number of hours.";

      for (const [input, valid, draft, error] of [
        [max, "24", "1,5", maxError],
        [max, "24", "1,2,3", maxError],
        [idle, "60", "1,5", idleError],
        [idle, "60", "1,2,3", idleError],
      ] as const) {
        await type(input, draft);
        await blur(input);
        expect(input.value).toBe(draft);
        await create(dialog);
        expectInvalid(dialog, input, error);
        expect(input.value).toBe(draft);
        expect(requests).toHaveLength(0);

        await type(input, valid);
        await blur(input);
        expectValid(dialog, input, error);
      }

      await create(dialog);
      await waitFor(() => expect(requests).toHaveLength(1), WAIT);
      expect(requests[0]!.idleTtl?.seconds).toBe(3_600n);
      expect(requests[0]!.maxTtl?.seconds).toBe(86_400n);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows no new error before the next submit",
    async () => {
      const { dialog, requests } = await openForm();
      const { vcpu, disk } = fields(dialog);
      await type(vcpu, "0");
      await create(dialog);
      expectInvalid(dialog, vcpu, VCPU_REQUIRED);

      await type(disk, "0");
      await blur(disk);
      expectValid(dialog, disk, DISK_REQUIRED);
      await create(dialog);
      expectInvalid(dialog, disk, DISK_REQUIRED);
      expect(requests).toHaveLength(0);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "clears a draft error when an arrow key replaces the draft with the same value",
    async () => {
      const { dialog } = await openForm();
      const { vcpu } = fields(dialog);
      await type(vcpu, "1");
      await type(vcpu, "0");
      await create(dialog);
      expectInvalid(dialog, vcpu, VCPU_REQUIRED);

      // The step from the draft `0` is 1, which is already the value, so no
      // value change and no input event follow.
      await act(async () => {
        fireEvent.keyDown(vcpu, { key: "ArrowUp" });
      });
      await act(async () => {
        fireEvent.keyUp(vcpu, { key: "ArrowUp" });
      });
      expect(vcpu.value).toBe("1");
      expectValid(dialog, vcpu, VCPU_REQUIRED);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "checks the TTL rule again when the maximum TTL or its checkbox changes",
    async () => {
      const { dialog, requests } = await openForm();
      const { idle, max } = fields(dialog);
      await type(idle, "120");
      await blur(idle);
      await type(max, "1");
      await blur(max);
      await create(dialog);
      expectInvalid(dialog, idle, IDLE_TOO_LONG);

      await type(max, "3");
      await blur(max);
      expectValid(dialog, idle, IDLE_TOO_LONG);

      await type(max, "1");
      await blur(max);
      expectInvalid(dialog, idle, IDLE_TOO_LONG);
      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("checkbox", { name: "No maximum TTL" }),
        );
      });
      expectValid(dialog, idle, IDLE_TOO_LONG);
      expect(requests).toHaveLength(0);
    },
    10 * WAIT.timeout + TEST_SETUP_MS,
  );

  const FIELDS = [
    { label: "vCPUs", max: MAX_INT32, rangeError: "from 1 to 2,147,483,647" },
    {
      label: "Disk (GiB)",
      max: MAX_DISK_GIB,
      rangeError: "from 1 to 8,589,934,591",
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
