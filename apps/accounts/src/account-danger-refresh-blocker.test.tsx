// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  ADMIN,
  createFakeApi,
  type FakeApi,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  rs.useRealTimers();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

function deletionStatusReads(api: FakeApi) {
  return api.calls.filter((call) => call.method === "GetAccountDeletionStatus")
    .length;
}

async function refreshAfterStaleWindow(api: FakeApi) {
  const before = deletionStatusReads(api);
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => {
    expect(deletionStatusReads(api)).toBeGreaterThan(before);
  });
}

describe("account danger zone deletion confirmation refresh", () => {
  test("closes the open confirmation and focuses the updated checklist when a refresh adds a blocker", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    api.userId = ADMIN;
    renderApp("/account/danger", {
      api,
      queryClient: createQueryClient(),
    });

    const deleteButton = (await screen.findByRole("button", {
      name: "Delete account",
    })) as HTMLButtonElement;
    expect(deleteButton.disabled).toBe(false);
    fireEvent.click(deleteButton);

    const dialog = await screen.findByRole("alertdialog");
    const input = within(dialog).getByLabelText("Type DELETE to confirm");
    expect(document.activeElement).toBe(input);

    // Leave the confirmation word empty and make the caller own one billing
    // account on the next successful status read.
    addBillingAccounts(api, 1);
    await refreshAfterStaleWindow(api);

    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
    const checklist = screen.getByRole("list", {
      name: "Account deletion preconditions",
    });
    expect(within(checklist).getByText("1 blocker")).toBeTruthy();
    expect(
      within(checklist).getByText(/You are the owner of Account 0001/),
    ).toBeTruthy();
    const opener = screen.getByRole("button", {
      name: "Delete account",
      description: "Resolve the billing ownership blocker above to continue.",
    }) as HTMLButtonElement;
    expect(opener.disabled).toBe(true);
    await waitFor(() => {
      expect(document.activeElement).toBe(checklist);
    });

    // The confirmation is already closed; Escape leaves the updated checklist
    // in place and sends no deletion request.
    fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
    expect(
      api.calls.filter((call) => call.method === "DeleteAccount"),
    ).toHaveLength(0);

    // Clearing the blocker does not reopen the discarded confirmation.
    const ownedAccountId = [...api.accounts.keys()].find(
      (id) => id !== ACCOUNT_ID,
    )!;
    api.accounts.get(ownedAccountId)!.deleted = true;
    await refreshAfterStaleWindow(api);
    await waitFor(() => {
      expect(
        (
          screen.getByRole("button", {
            name: "Delete account",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(false);
    });
    expect(screen.queryByRole("alertdialog")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Delete account" }));
    const reopened = await screen.findByRole("alertdialog");
    const reopenedInput = within(reopened).getByLabelText(
      "Type DELETE to confirm",
    ) as HTMLInputElement;
    expect(reopenedInput.value).toBe("");
  });

  test("keeps the confirmation and typed word after a failed refresh and returns focus to the opener on Escape", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    api.userId = ADMIN;
    renderApp("/account/danger", {
      api,
      queryClient: createQueryClient(),
    });

    const deleteButton = (await screen.findByRole("button", {
      name: "Delete account",
    })) as HTMLButtonElement;
    fireEvent.click(deleteButton);
    const dialog = await screen.findByRole("alertdialog");
    const input = within(dialog).getByLabelText(
      "Type DELETE to confirm",
    ) as HTMLInputElement;
    fireEvent.change(input, { target: { value: "DEL" } });

    api.failNext.set(
      "GetAccountDeletionStatus",
      new ConnectError("read failed", Code.Internal),
    );
    await refreshAfterStaleWindow(api);
    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(
      (
        within(screen.getByRole("alertdialog")).getByLabelText(
          "Type DELETE to confirm",
        ) as HTMLInputElement
      ).value,
    ).toBe("DEL");

    fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
    await waitFor(() => {
      expect(document.activeElement).toBe(deleteButton);
    });
  });
});
