// SPDX-License-Identifier: Apache-2.0
// A create request that the control plane refused because no device can run
// the sandbox now.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import type { Transport } from "@connectrpc/connect";
import {
  type CreateSandboxRequest,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const SANDBOXES = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const TIMEOUT = 8 * DEFAULT_WAIT_MS + TEST_SETUP_MS;

/**
 * Records every create request. `lose` replies to a call with a lost response
 * instead of the reply of the mock, and does not let the mock handle it.
 */
function recordingTransport(lose: (call: number) => boolean = () => false) {
  const mock = createMockTransport();
  const requests: CreateSandboxRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "CreateSandbox") return mock.unary(method, ...rest);
      requests.push(rest[3] as CreateSandboxRequest);
      if (lose(requests.length)) {
        throw new ConnectError("Response lost", Code.Unavailable);
      }
      return mock.unary(method, ...rest);
    },
  };
  const count = async () =>
    (
      await createClient(SandboxService, mock).listSandboxes({
        organizationId: MOCK_IDS.acme,
      })
    ).sandboxes.length;
  return { transport, requests, count };
}

async function openForm() {
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  await settle(60);
  return within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
}

async function click(dialog: ReturnType<typeof within>, name: string) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("button", { name }));
  });
  await settle(60);
}

async function chooseDevice(dialog: ReturnType<typeof within>, name: string) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Device" }));
  });
  const option = await screen.findByRole("option", { name });
  await act(async () => {
    fireEvent.click(option);
  });
}

async function typeVcpus(dialog: ReturnType<typeof within>, value: string) {
  const input = dialog.getByLabelText("vCPUs");
  await act(async () => {
    fireEvent.input(input, { target: { value } });
    fireEvent.blur(input);
  });
}

const refusal = (reason: string) =>
  `No device can run the sandbox now, so no sandbox was created. Server message: no device can run the sandbox: ${reason}`;
const EARLIER = /The result of an earlier request .* was never confirmed/;

describe("create sandbox refused because no device can run it", () => {
  for (const [name, fill, correct, reason] of [
    [
      "a full device",
      // build-box-1 has 14 free vCPUs under a limit of 16 per sandbox.
      async (dialog: ReturnType<typeof within>) => {
        await chooseDevice(dialog, "build-box-1 (Online)");
        await typeVcpus(dialog, "16");
      },
      async (dialog: ReturnType<typeof within>) => typeVcpus(dialog, "2"),
      "running sandboxes hold the vCPU capacity",
    ],
    [
      "an offline device",
      async (dialog: ReturnType<typeof within>) =>
        chooseDevice(dialog, "studio-mac (Offline)"),
      async (dialog: ReturnType<typeof within>) =>
        chooseDevice(dialog, "build-box-1 (Online)"),
      "the device is offline",
    ],
  ] as const) {
    test(
      `shows the reason of ${name} and lets the user correct the request`,
      async () => {
        const api = recordingTransport();
        renderConsole(SANDBOXES, { transport: api.transport });
        const dialog = await openForm();
        const before = await api.count();
        await fill(dialog);
        await click(dialog, "Create");

        expect(dialog.getByRole("alert").textContent).toBe(refusal(reason));
        expect(await api.count()).toBe(before);
        for (const label of ["vCPUs", "Memory (MiB)", "Disk (GiB)", "Labels"]) {
          expect(dialog.getByLabelText<HTMLInputElement>(label).disabled).toBe(
            false,
          );
        }
        expect(
          dialog.getByRole<HTMLButtonElement>("combobox", { name: "Device" })
            .disabled,
        ).toBe(false);
        expect(dialog.queryByText(EARLIER)).toBeNull();
        expect(
          dialog.queryByRole("button", { name: "Retry original request" }),
        ).toBeNull();

        await click(dialog, "Cancel");
        const reopened = await openForm();
        expect(reopened.queryByText(EARLIER)).toBeNull();

        await correct(reopened);
        await click(reopened, "Create");
        expect(await api.count()).toBe(before + 1);
        expect(api.requests).toHaveLength(2);
        expect(api.requests[1]!.idempotencyKey).not.toBe(
          api.requests[0]!.idempotencyKey,
        );
      },
      TIMEOUT,
    );
  }

  test(
    "keeps an uncertain request and shows the reason of its retry",
    async () => {
      // The first and the third response are lost. The second call reaches
      // the mock, which refuses it for the offline device.
      const api = recordingTransport((call) => call !== 2);
      renderConsole(SANDBOXES, { transport: api.transport });
      const dialog = await openForm();
      await chooseDevice(dialog, "studio-mac (Offline)");
      await click(dialog, "Create");
      const uncertain =
        "The sandbox may have been created. Retry the original request to recover the sandbox.";
      expect(dialog.getByRole("alert").textContent).toBe(uncertain);

      await click(dialog, "Retry original request");
      expect(dialog.getByRole("alert").textContent).toBe(
        `${uncertain}The latest retry was refused because no device could run the sandbox. Server message: no device can run the sandbox: the device is offline`,
      );
      expect(dialog.getByLabelText<HTMLInputElement>("vCPUs").disabled).toBe(
        true,
      );

      // A later outcome without the reason drops it.
      await click(dialog, "Retry original request");
      expect(dialog.getByRole("alert").textContent).toBe(uncertain);
      expect(api.requests).toEqual([
        api.requests[0],
        api.requests[0],
        api.requests[0],
      ]);
    },
    TIMEOUT,
  );
});
