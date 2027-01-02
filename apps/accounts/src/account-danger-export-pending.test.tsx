// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const deferrals = createDeferralRegistry();

function exportCalls(api: FakeApi) {
  return api.calls.filter((call) => call.method === "RequestDataExport");
}

function exportButton() {
  return screen.getByRole("button", {
    name: "Request data export",
  }) as HTMLButtonElement;
}

function nonemptyAlerts(): string[] {
  return screen
    .queryAllByRole("alert")
    .filter((alert) => !alert.hasAttribute("data-ui-sdk-announcer"))
    .map((alert) => alert.textContent?.trim() ?? "")
    .filter((text) => text !== "");
}

afterEach(async () => {
  cleanup();
  deferrals.releaseAll();
  toast.dismiss();
  await settle();
  window.localStorage.clear();
  window.sessionStorage.clear();
  document.documentElement.lang = "en";
});

describe("account danger zone pending data export", () => {
  test("keeps a pending export disabled after leaving and returning to Danger zone", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const api = createFakeApi();
    const held = deferrals.deferNextCall(api, "RequestDataExport");
    renderApp("/account/danger", { api });

    await screen.findByRole("button", { name: "Request data export" });
    expect(exportButton().disabled).toBe(false);
    fireEvent.click(exportButton());
    await waitFor(() => expect(exportCalls(api)).toHaveLength(1));
    expect(exportButton().disabled).toBe(true);

    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    await screen.findByRole("heading", { name: "Preferences", level: 1 });
    fireEvent.click(screen.getByRole("link", { name: "Danger zone" }));
    await screen.findByRole("heading", { name: "Danger zone", level: 1 });

    const returnedButton = await screen.findByRole<HTMLButtonElement>(
      "button",
      { name: "Request data export" },
    );
    expect(returnedButton.disabled).toBe(true);
    await act(async () => {
      fireEvent.click(returnedButton);
    });
    expect(exportCalls(api)).toHaveLength(1);

    await act(async () => held.release());
    await waitFor(() => {
      expect(screen.queryByText("Last export: Never")).toBeNull();
    });
    await waitFor(() => expect(successToasts).toHaveBeenCalledTimes(1));
    expect(successToasts.mock.calls[0]?.[0]).toBe(
      "Account data export sent to your primary email address.",
    );
    await settle();
    expect(exportButton().disabled).toBe(false);
    expect(exportCalls(api)).toHaveLength(1);
    expect(errorToasts).not.toHaveBeenCalled();
    expect(
      screen.queryByText(
        "Delino Accounts is not available right now. Try again in a moment.",
      ),
    ).toBeNull();
  });

  test("reports one failure toast when a pending export fails after leaving Danger zone", async () => {
    using successToasts = rs.spyOn(toast, "success");
    using errorToasts = rs.spyOn(toast, "error");
    const api = createFakeApi();
    const held = deferrals.deferNextCall(api, "RequestDataExport");
    renderApp("/account/danger", { api });

    await screen.findByRole("button", { name: "Request data export" });
    fireEvent.click(exportButton());
    await waitFor(() => expect(exportCalls(api)).toHaveLength(1));

    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    await screen.findByRole("heading", { name: "Preferences", level: 1 });
    await act(async () =>
      held.fail(new ConnectError("export rejected", Code.Internal)),
    );
    await waitFor(() => expect(errorToasts).toHaveBeenCalledTimes(1));
    expect(errorToasts.mock.calls[0]?.[0]).toBe(
      "Something went wrong. Try again.",
    );
    expect(successToasts).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("link", { name: "Danger zone" }));
    await screen.findByRole("heading", { name: "Danger zone", level: 1 });
    await waitFor(() => expect(exportButton().disabled).toBe(false));
    expect(exportCalls(api)).toHaveLength(1);
    expect(nonemptyAlerts()).toEqual([]);
  });
});
