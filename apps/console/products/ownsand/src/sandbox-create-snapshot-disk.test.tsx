// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const MINIMUM = "The selected source needs a disk of at least 40 GiB.";
const ERROR =
  "Enter at least 40 GiB, the disk size that the selected source needs.";

function recordCreates() {
  const mock = createMockTransport({ snapshotDiskGib: 40 });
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

async function chooseSource(
  dialog: ReturnType<typeof within>,
  name: string | RegExp,
) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Source" }));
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

describe("create sandbox disk for a snapshot source", () => {
  for (const [kind, option] of [
    ["snapshot", /^Snapshot /],
    ["template", "Template: node-24-toolchain"],
  ] as const) {
    test(`shows the disk of the ${kind} and blocks a smaller disk`, async () => {
      const { transport, requests } = recordCreates();
      const dialog = await openForm(transport);
      expect(dialog.queryByText(MINIMUM)).toBeNull();

      await chooseSource(dialog, option);
      expect(dialog.getByText(MINIMUM)).toBeTruthy();

      await create(dialog);
      expect(requests).toHaveLength(0);
      const disk = dialog.getByLabelText("Disk (GiB)");
      expect(disk.getAttribute("aria-invalid")).toBe("true");
      expect(dialog.getByText(ERROR)).toBeTruthy();

      await act(async () => {
        fireEvent.input(disk, { target: { value: "40" } });
        fireEvent.blur(disk);
      });
      await settle();
      expect(dialog.queryByText(ERROR)).toBeNull();
      await create(dialog);
      expect(requests.map((request) => request.resources?.diskGib)).toEqual([
        40n,
      ]);
    });
  }

  test("drops the minimum when the source changes back to a base image", async () => {
    const { transport, requests } = recordCreates();
    const dialog = await openForm(transport);
    await chooseSource(dialog, /^Snapshot /);
    expect(dialog.getByText(MINIMUM)).toBeTruthy();

    await chooseSource(dialog, "Linux base image");
    expect(dialog.queryByText(MINIMUM)).toBeNull();
    await create(dialog);
    expect(requests.map((request) => request.resources?.diskGib)).toEqual([
      20n,
    ]);
  });
});
