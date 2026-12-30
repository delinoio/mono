// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS } from "./mock/mock-api.ts";
import {
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test("Create waits for the source lists and sends nothing before the Source shows", async () => {
  const held = holdingTransport(["ListSnapshots"]);
  onFixtureTeardown(held.releaseAll);
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
    transport: held.transport,
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  const dialog = within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
  await waitFor(() => expect(held.calls.ListSnapshots?.length).toBe(1));
  await settle(60);

  expect(dialog.getByRole("status", { name: "Loading sources" })).toBeTruthy();
  expect(dialog.queryByRole("combobox", { name: "Source" })).toBeNull();
  const create = dialog.getByRole("button", { name: "Create" });
  expect((create as HTMLButtonElement).disabled).toBe(true);
  // Enter in a field submits the form without the button.
  const form = create.closest("form")!;
  await act(async () => {
    fireEvent.submit(form);
  });
  await settle(60);
  expect(held.seen.CreateSandbox ?? 0).toBe(0);

  await act(async () => {
    held.calls.ListSnapshots[0].settle();
  });
  await waitFor(() =>
    expect(dialog.getByRole("combobox", { name: "Source" })).toBeTruthy(),
  );
  await waitFor(() =>
    expect(
      (dialog.getByRole("button", { name: "Create" }) as HTMLButtonElement)
        .disabled,
    ).toBe(false),
  );
});
