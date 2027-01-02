// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import en from "../i18n/messages/en.json";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
  toast.dismiss();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

function deletionStatusReads(api: FakeApi) {
  return api.calls.filter((call) => call.method === "GetAccountDeletionStatus")
    .length;
}

describe("account danger zone data export refresh", () => {
  test("keeps the confirmed export date when the status refresh fails and after retrying", async () => {
    using successToast = rs.spyOn(toast, "success");
    const api = createFakeApi();
    renderApp("/account/danger", { api });

    expect(await screen.findByText("Last export: Never")).toBeTruthy();
    api.now = () => Date.parse("2026-12-15T12:00:00Z");
    api.failNext.set(
      "GetAccountDeletionStatus",
      new ConnectError("read failed", Code.Internal),
    );
    fireEvent.click(
      screen.getByRole("button", { name: "Request data export" }),
    );

    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    await waitFor(() => {
      expect(successToast).toHaveBeenCalledWith(
        en["account.danger.exportRequested"],
      );
      expect(screen.getByText("Last export: Dec 15, 2026")).toBeTruthy();
    });
    expect(screen.queryByText("Last export: Never")).toBeNull();
    expect(deletionStatusReads(api)).toBe(2);

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => {
      expect(deletionStatusReads(api)).toBe(3);
      expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
    });
    expect(screen.getByText("Last export: Dec 15, 2026")).toBeTruthy();
    expect(screen.queryByText("Last export: Never")).toBeNull();
    expect(
      api.calls.filter((call) => call.method === "RequestDataExport"),
    ).toHaveLength(1);
  });
});
