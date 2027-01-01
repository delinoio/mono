// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import en from "../i18n/messages/en.json";
import { addBillingAccounts, createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

const SECOND_ACCOUNT_ID = "0193a1b2-0001-7000-8000-000000000001";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

describe("account danger zone blocker hint", () => {
  test("names each blocker with two rows and returns to the singular hint after a refresh with one row", async () => {
    const api = createFakeApi();
    // The seeded account already belongs to the signed-in owner.
    addBillingAccounts(api, 1);
    const { queryClient } = await renderAppWithI18n("/account/danger", {
      api,
    });

    expect(await screen.findByText("2 blockers")).toBeTruthy();
    expect(
      screen.getByText(en["account.danger.resolveBlockersPluralHint"]),
    ).toBeTruthy();
    expect(
      screen.queryByText(en["account.danger.resolveBlockersHint"]),
    ).toBeNull();
    expect(document.querySelectorAll(".checklist-row-blocked")).toHaveLength(2);

    api.accounts.get(SECOND_ACCOUNT_ID)!.deleted = true;
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });

    await waitFor(() => {
      expect(screen.getByText("1 blocker")).toBeTruthy();
    });
    expect(
      screen.getByText(en["account.danger.resolveBlockersHint"]),
    ).toBeTruthy();
    expect(
      screen.queryByText(en["account.danger.resolveBlockersPluralHint"]),
    ).toBeNull();
    expect(document.querySelectorAll(".checklist-row-blocked")).toHaveLength(1);
  });
});
