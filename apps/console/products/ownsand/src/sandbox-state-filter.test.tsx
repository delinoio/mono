// SPDX-License-Identifier: Apache-2.0
import { type Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { type ListSandboxesRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const checkbox = () =>
  screen.getByRole("checkbox", {
    name: "Show ended sandboxes",
  }) as HTMLElement;

const isChecked = () => checkbox().getAttribute("aria-checked") === "true";
const isDisabled = () =>
  checkbox().hasAttribute("disabled") ||
  checkbox().getAttribute("aria-disabled") === "true";

/** Chooses `name` in the State filter. */
async function chooseState(name: string) {
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: "State" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name }, WAIT));
  });
}

function recordingTransport() {
  const mock = createMockTransport();
  const requests: ListSandboxesRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "ListSandboxes") {
        requests.push(args[3] as ListSandboxesRequest);
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, requests };
}

const searchBox = () =>
  screen.getByRole("searchbox", {
    name: "Search sandboxes",
  }) as HTMLInputElement;

const rowTexts = () =>
  [...document.querySelectorAll("tbody tr")].map((row) => row.textContent);

describe("returning to the sandbox list", () => {
  test("restores a label search and state filter after browser Back from a sandbox", async () => {
    const list = `/orgs/${MOCK_IDS.acme}/sandboxes`;
    const detail = `${list}/${MOCK_IDS.runningSandbox}`;
    renderConsole(list);
    await screen.findByText("Paused", {}, WAIT);

    await chooseState("Running");
    await screen.findByText("Running", { selector: "td *, td" }, WAIT);
    await act(async () => {
      fireEvent.input(searchBox(), { target: { value: "integration-tests" } });
    });
    const matchingRows = rowTexts();
    expect(matchingRows).toHaveLength(1);
    expect(matchingRows[0]).toContain(shortIdText(MOCK_IDS.runningSandbox));

    await act(async () => {
      fireEvent.click(
        screen.getByRole("link", {
          name: shortIdText(MOCK_IDS.runningSandbox),
        }),
      );
    });
    await screen.findByRole("heading", { level: 1 });
    expect(window.location.pathname).toBe(detail);

    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    await screen.findByRole("heading", { level: 1, name: "Sandboxes" }, WAIT);

    expect(searchBox().value).toBe("integration-tests");
    expect(
      screen.getByRole("combobox", { name: "State" }).textContent,
    ).toContain("Running");
    await waitFor(() => expect(rowTexts()).toEqual(matchingRows), WAIT);
  });

  for (const mount of [
    undefined,
    { organizationPath: "/orgs/acme", organizationId: MOCK_IDS.acme },
  ]) {
    test(
      `restores the search, the filters and the rows${mount ? " in the mounted console" : ""}`,
      async () => {
        const list = mount
          ? `${mount.organizationPath}/ownsand`
          : `/orgs/${MOCK_IDS.acme}/sandboxes`;
        renderConsole(list, { mount });
        await screen.findByText("Paused", {}, WAIT);
        await act(async () => {
          fireEvent.click(checkbox());
        });
        await chooseState("Running");
        await screen.findByText("Running", { selector: "td *, td" }, WAIT);
        await act(async () => {
          fireEvent.input(searchBox(), { target: { value: "-" } });
        });
        await waitFor(() => expect(rowTexts()).not.toHaveLength(0), WAIT);
        const rows = rowTexts();

        await act(async () => {
          fireEvent.click(screen.getByRole("link", { name: "Devices" }));
        });
        await screen.findByRole("heading", { name: "Devices" }, WAIT);
        await act(async () => {
          window.history.back();
        });
        await screen.findByRole("heading", { name: "Sandboxes" }, WAIT);

        expect(window.location.pathname).toBe(list);
        expect(window.location.search).toBe("");
        expect(searchBox().value).toBe("-");
        expect(
          screen.getByRole("combobox", { name: "State" }).textContent,
        ).toContain("Running");
        await waitFor(() => expect(rowTexts()).toEqual(rows), WAIT);

        // The saved preference returns with the filters.
        await chooseState("All states");
        await waitFor(() => expect(isDisabled()).toBe(false), WAIT);
        expect(isChecked()).toBe(true);
      },
      12 * WAIT.timeout + TEST_SETUP_MS,
    );
  }
});

describe("Show ended sandboxes with a state filter", () => {
  // The case has eleven serial WAIT lookups, so the default test timeout can
  // expire before they finish. Remove this budget if the waits fit the default.
  test(
    "follows the selected state and restores the saved preference",
    async () => {
      const { transport, requests } = recordingTransport();
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
      await screen.findByText("Paused", {}, WAIT);
      expect(isChecked()).toBe(false);
      expect(isDisabled()).toBe(false);

      // Save the preference under All states.
      await act(async () => {
        fireEvent.click(checkbox());
      });
      await waitFor(() => expect(isChecked()).toBe(true), WAIT);

      // An ended state is checked and locked, and the request sends false.
      await chooseState("Deleted");
      await waitFor(() => expect(isDisabled()).toBe(true), WAIT);
      expect(isChecked()).toBe(true);
      await screen.findByText("Deleted", { selector: "td *, td" }, WAIT);
      expect(requests.at(-1)).toMatchObject({
        state: SandboxState.DELETED,
        includeEnded: false,
      });

      // A state with no rows still reads as ended.
      await chooseState("Failed");
      await screen.findByText("No sandboxes match", {}, WAIT);
      expect(isChecked()).toBe(true);
      expect(isDisabled()).toBe(true);

      // Another explicit state is unchecked and locked, even with the saved preference.
      await chooseState("Paused");
      await waitFor(() => expect(isChecked()).toBe(false), WAIT);
      expect(isDisabled()).toBe(true);
      expect(requests.at(-1)).toMatchObject({
        state: SandboxState.PAUSED,
        includeEnded: false,
      });

      // All states unlocks the checkbox and restores the saved preference.
      await chooseState("All states");
      await waitFor(() => expect(isDisabled()).toBe(false), WAIT);
      expect(isChecked()).toBe(true);
      expect(requests.at(-1)).toMatchObject({
        state: undefined,
        includeEnded: true,
      });
    },
    11 * WAIT.timeout + TEST_SETUP_MS,
  );
});
