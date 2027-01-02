// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import type { ListSandboxesResponse } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast, ToastRegion } from "delino-ui/toast";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  holdingTransport,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const LIST_PATH = `/orgs/${MOCK_IDS.acme}/sandboxes`;
const FIRST_SANDBOX = MOCK_IDS.runningSandbox;
const MOUNT = {
  organizationPath: "/orgs/studio",
  organizationId: MOCK_IDS.acme,
};
const MOUNTED_LIST_PATH = `${MOUNT.organizationPath}/ownsand`;
const MOUNTED_ORIGIN_PATH = `${MOUNTED_LIST_PATH}/sandboxes/${FIRST_SANDBOX}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

test(
  "a Pause completion while viewing another sandbox links the originating sandbox",
  async () => {
    let secondSandboxId: string | undefined;
    const mock = createMockTransport({ extraSandboxes: 1 });
    const capturing: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (method.name === "ListSandboxes") {
          const { sandboxes } = response.message as ListSandboxesResponse;
          secondSandboxId = sandboxes.find(
            (sandbox) => sandbox.labels.extra === "0",
          )?.sandboxId;
        }
        return response;
      },
    };
    const held = holdingTransport(["PauseSandbox"], undefined, capturing);
    renderConsole(LIST_PATH, { transport: held.transport });

    const firstLink = await screen.findByRole(
      "link",
      { name: shortIdText(FIRST_SANDBOX) },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(firstLink);
    });
    const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
    await act(async () => {
      fireEvent.click(pause);
    });
    await waitFor(() => expect(held.calls.PauseSandbox).toHaveLength(1), WAIT);

    await act(async () => {
      window.history.back();
    });
    await settle(40);
    await waitFor(() => expect(secondSandboxId).toBeDefined(), WAIT);
    const secondLink = await screen.findByRole(
      "link",
      { name: shortIdText(secondSandboxId!) },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(secondLink);
    });
    await screen.findByRole("button", { name: "Pause" }, WAIT);
    expect(screen.getByText("Running")).toBeTruthy();
    expect(document.querySelector(".dui-toast")).toBeNull();

    await act(async () => {
      held.calls.PauseSandbox![0]!.settle();
    });
    const notice = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '.dui-toast[data-type="success"]',
      );
      expect(element?.textContent).toContain("Sandbox paused.");
      return element!;
    }, WAIT);
    expect(notice.textContent).toContain(shortIdText(FIRST_SANDBOX));
    const originLink = within(notice).getByRole("link", {
      name: `Sandbox ${shortIdText(FIRST_SANDBOX)}`,
    });
    expect(originLink.getAttribute("href")).toBe(
      `${LIST_PATH}/${FIRST_SANDBOX}`,
    );
    // The second sandbox stays running and keeps its Pause action.
    expect(screen.getByText("Running")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Pause" })).toBeTruthy();

    await act(async () => {
      window.history.back();
    });
    await settle(40);
    const firstRow = (
      await screen.findByRole(
        "link",
        { name: shortIdText(FIRST_SANDBOX) },
        WAIT,
      )
    ).closest("tr");
    const secondRow = (
      await screen.findByRole(
        "link",
        { name: shortIdText(secondSandboxId!) },
        WAIT,
      )
    ).closest("tr");
    expect(within(firstRow!).getByText("Paused")).toBeTruthy();
    expect(within(secondRow!).getByText("Running")).toBeTruthy();
  },
  TEST_SETUP_MS + 5 * WAIT.timeout,
);

test(
  "a pending Pause completion renders in the destination product toast region after a product switch",
  async () => {
    const held = holdingTransport(["PauseSandbox"]);
    renderConsole(MOUNTED_ORIGIN_PATH, {
      transport: held.transport,
      mount: MOUNT,
    });
    const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
    await act(async () => {
      fireEvent.click(pause);
    });
    await waitFor(() => expect(held.calls.PauseSandbox).toHaveLength(1), WAIT);

    // A product switch unmounts OwnSand and mounts another product's toast
    // region, which has no OwnSand router context.
    cleanup();
    window.history.pushState(null, "", `${MOUNT.organizationPath}/sandcrew`);
    render(<ToastRegion aria-label="Notifications" />);
    expect(document.querySelector(".dui-toast")).toBeNull();

    await act(async () => {
      held.calls.PauseSandbox![0]!.settle();
    });
    const notice = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '.dui-toast[data-type="success"]',
      );
      expect(element?.textContent).toContain("Sandbox paused.");
      return element!;
    }, WAIT);
    expect(notice.textContent).toContain(shortIdText(FIRST_SANDBOX));
    const originLink = within(notice).getByRole("link", {
      name: `Sandbox ${shortIdText(FIRST_SANDBOX)}`,
    });
    expect(originLink.getAttribute("href")).toBe(MOUNTED_ORIGIN_PATH);
  },
  TEST_SETUP_MS + 5 * WAIT.timeout,
);

test(
  "a visible late notification survives a product switch",
  async () => {
    const held = holdingTransport(["PauseSandbox"]);
    renderConsole(MOUNTED_LIST_PATH, {
      transport: held.transport,
      mount: MOUNT,
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole(
          "link",
          { name: shortIdText(FIRST_SANDBOX) },
          WAIT,
        ),
      );
    });
    const pause = await screen.findByRole("button", { name: "Pause" }, WAIT);
    await act(async () => {
      fireEvent.click(pause);
    });
    await waitFor(() => expect(held.calls.PauseSandbox).toHaveLength(1), WAIT);

    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Go to sandboxes" }));
    });
    await act(async () => {
      held.calls.PauseSandbox![0]!.settle();
    });
    const notice = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '.dui-toast[data-type="success"]',
      );
      expect(element?.textContent).toContain("Sandbox paused.");
      return element!;
    }, WAIT);
    const visibleLink = within(notice).getByRole("link", {
      name: `Sandbox ${shortIdText(FIRST_SANDBOX)}`,
    });
    expect(visibleLink.getAttribute("href")).toBe(MOUNTED_ORIGIN_PATH);

    cleanup();
    window.history.pushState(null, "", `${MOUNT.organizationPath}/sandcrew`);
    render(<ToastRegion aria-label="Notifications" />);
    const switched = await waitFor(() => {
      const element = document.querySelector<HTMLElement>(
        '.dui-toast[data-type="success"]',
      );
      expect(element?.textContent).toContain("Sandbox paused.");
      return element!;
    }, WAIT);
    const originLink = within(switched).getByRole("link", {
      name: `Sandbox ${shortIdText(FIRST_SANDBOX)}`,
    });
    expect(originLink.getAttribute("href")).toBe(MOUNTED_ORIGIN_PATH);
  },
  TEST_SETUP_MS + 5 * WAIT.timeout,
);
