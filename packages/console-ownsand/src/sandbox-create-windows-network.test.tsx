// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import type { Transport } from "@connectrpc/connect";
import {
  BaseImage,
  GuestOs,
  NetworkMode,
} from "@delino/ownsand-protos/v1/common_pb";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const EXPLANATION =
  "Windows sandboxes cannot use the network, so No network is selected.";

function recordCreates(mock: Transport = createMockTransport()) {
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
  return { transport, requests };
}

async function openForm(transport: Transport) {
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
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

async function chooseSource(dialog: ReturnType<typeof within>, name: string) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Source" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name }));
  });
}

async function chooseNetwork(dialog: ReturnType<typeof within>, name: string) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Network" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name }));
  });
}

async function create(dialog: ReturnType<typeof within>) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("button", { name: "Create" }));
  });
  await settle(60);
}

describe("create sandbox network for a Windows source", () => {
  test("sends No network, explains it and disables Outbound access for the Windows base image", async () => {
    const { transport, requests } = recordCreates();
    const dialog = await openForm(transport);
    expect(dialog.queryByText(EXPLANATION)).toBeNull();
    expect(dialog.getByRole("combobox", { name: "Network" }).textContent).toBe(
      "Outbound access",
    );

    await chooseSource(dialog, "Windows base image");

    expect(dialog.getByText(EXPLANATION)).toBeTruthy();
    expect(dialog.getByRole("combobox", { name: "Network" }).textContent).toBe(
      "No network",
    );
    await act(async () => {
      fireEvent.click(dialog.getByRole("combobox", { name: "Network" }));
    });
    expect(
      screen
        .getByRole("option", { name: "Outbound access" })
        .getAttribute("aria-disabled"),
    ).toBe("true");
    await act(async () => {
      fireEvent.keyDown(document.activeElement ?? document.body, {
        key: "Escape",
      });
    });

    await create(dialog);

    expect(requests.map((request) => request.network?.mode)).toEqual([
      NetworkMode.NONE,
    ]);
  });

  test("creates the sandbox on a Windows-capable device, which the control plane refuses with outbound access", async () => {
    const { transport, requests } = recordCreates(
      createMockTransport({
        deviceCapabilities: {
          [MOCK_IDS.buildBox]: {
            guestOses: [GuestOs.LINUX, GuestOs.WINDOWS],
            builtBaseImages: [BaseImage.LINUX, BaseImage.WINDOWS],
          },
        },
      }),
    );
    const dialog = await openForm(transport);
    await chooseSource(dialog, "Windows base image");

    await create(dialog);

    expect(requests.map((request) => request.network?.mode)).toEqual([
      NetworkMode.NONE,
    ]);
    // The mock accepted the request, so the dialog closed.
    expect(
      screen.queryByRole("dialog", { name: "Create a sandbox" }),
    ).toBeNull();
  });

  test("restores the chosen network and removes the explanation when the source changes back", async () => {
    const { transport, requests } = recordCreates();
    const dialog = await openForm(transport);
    await chooseSource(dialog, "Windows base image");
    expect(dialog.getByText(EXPLANATION)).toBeTruthy();

    await chooseSource(dialog, "Linux base image");

    expect(dialog.queryByText(EXPLANATION)).toBeNull();
    expect(dialog.getByRole("combobox", { name: "Network" }).textContent).toBe(
      "Outbound access",
    );
    await create(dialog);
    expect(requests.map((request) => request.network?.mode)).toEqual([
      NetworkMode.OUTBOUND,
    ]);
  });

  test("keeps a No network choice across a Windows source and back", async () => {
    const { transport } = recordCreates();
    const dialog = await openForm(transport);
    await chooseNetwork(dialog, "No network");
    await chooseSource(dialog, "Windows base image");
    await chooseSource(dialog, "Linux base image");
    expect(dialog.getByRole("combobox", { name: "Network" }).textContent).toBe(
      "No network",
    );
  });
});
