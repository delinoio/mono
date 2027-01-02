// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  UpdateBillingAccountRequestSchema,
  UpdateBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ORIGINAL_NAME = "Acme Robotics";

async function interceptAccount(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const billingAccount = {
    billingAccountId: ACCOUNT_ID,
    name: ORIGINAL_NAME,
    callerRole: BillingAccountRole.ADMIN,
  };
  const submittedNames: string[] = [];
  // Records every request that named another billing account. A test fails
  // when this list is not empty, so a wrong or empty ID cannot pass silently.
  const wrongAccountRequests: { method: string; billingAccountId: string }[] =
    [];
  const gates = new Map<
    string,
    { markStarted: () => void; released: Promise<void> }
  >();
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const method = new URL(route.request.url).pathname.split("/").pop()!;
    const update = method === "UpdateBillingAccount";
    // The route API exposes a string. These fixture requests use ASCII.
    const postData = new TextEncoder().encode(route.request.postData);
    const updateRequest = update
      ? fromBinary(UpdateBillingAccountRequestSchema, postData)
      : undefined;
    const getRequest =
      method === "GetBillingAccount"
        ? fromBinary(GetBillingAccountRequestSchema, postData)
        : undefined;
    const requestedAccountId = (updateRequest ?? getRequest)?.billingAccountId;
    if (requestedAccountId !== undefined && requestedAccountId !== ACCOUNT_ID) {
      // Answer before the gate and before any mutation, so a wrong or empty ID
      // can neither change the fixture account nor confirm a save.
      wrongAccountRequests.push({
        method,
        billingAccountId: requestedAccountId,
      });
      await route.fulfill({
        status: 404,
        headers,
        contentType: "application/json",
        body: JSON.stringify({
          code: "not_found",
          message: "billing account not found",
        }),
      });
      return;
    }
    if (updateRequest !== undefined) submittedNames.push(updateRequest.name);
    const gate = gates.get(method);
    if (gate !== undefined) {
      gates.delete(method);
      gate.markStarted();
      await gate.released;
    }
    if (updateRequest !== undefined) billingAccount.name = updateRequest.name;
    const body = update
      ? toBinary(
          UpdateBillingAccountResponseSchema,
          create(UpdateBillingAccountResponseSchema, { billingAccount }),
        )
      : method === "GetBillingAccount"
        ? toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, { billingAccount }),
          )
        : new Uint8Array();
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
  return {
    submittedNames,
    wrongAccountRequests,
    renameElsewhere(name: string) {
      billingAccount.name = name;
    },
    holdNext(method: "GetBillingAccount") {
      let markStarted!: () => void;
      let release!: () => void;
      const started = new Promise<void>((resolve) => {
        markStarted = resolve;
      });
      const released = new Promise<void>((resolve) => {
        release = resolve;
      });
      gates.set(method, { markStarted, released });
      return { started, release };
    },
  };
}

describe("billing account name", () => {
  for (const fetchedName of ["Beta", ORIGINAL_NAME]) {
    test(`follows a successful post-save read of ${fetchedName}`, async ({
      app,
      browser,
      screen,
    }) => {
      const api = await interceptAccount(browser, app.baseUrl);
      await app.open(ACCOUNT_PATH);
      await screen.getByRole("link", "Settings").click();
      const field = screen.getByRole("textbox", "Billing account name");
      const save = screen
        .getByRole("region", "Name")
        .getByRole("button", "Save Name");
      const refetch = api.holdNext("GetBillingAccount");
      try {
        await field.fill("  Alpha  ");
        await save.click();
        await refetch.started;
        await expect(field).toHaveValue("Alpha");
        await expect(save).toBeDisabled();
        await app.screenshot("concurrent-rename-pending");

        api.renameElsewhere(fetchedName);
        refetch.release();
        await expect(save).toBeEnabled();
        await expect(screen.getByRole("link", fetchedName)).toBeVisible();
        await app.screenshot("concurrent-rename-read-complete");
        await expect(field).toHaveValue(fetchedName);
        await save.click();
        await expect(save).toBeEnabled();
        expect(api.submittedNames).toEqual(["Alpha", fetchedName]);
        expect(api.wrongAccountRequests).toEqual([]);
      } finally {
        refetch.release();
      }
    });
  }

  test("preserves a later draft when the post-save read returns a concurrent rename", async ({
    app,
    browser,
    screen,
  }) => {
    const api = await interceptAccount(browser, app.baseUrl);
    await app.open(ACCOUNT_PATH);
    await screen.getByRole("link", "Settings").click();
    const field = screen.getByRole("textbox", "Billing account name");
    const save = screen
      .getByRole("region", "Name")
      .getByRole("button", "Save Name");
    const refetch = api.holdNext("GetBillingAccount");
    try {
      await field.fill("  Alpha  ");
      await save.click();
      await refetch.started;
      await expect(field).toHaveValue("Alpha");
      await field.fill("  Gamma  ");
      api.renameElsewhere("Beta");
      refetch.release();

      await expect(screen.getByRole("link", "Beta")).toBeVisible();
      await expect(field).toHaveValue("  Gamma  ");
      await app.screenshot("concurrent-rename-draft-preserved");
      await save.click();
      await expect(screen.getByRole("link", "Gamma")).toBeVisible();
      expect(api.submittedNames).toEqual(["Alpha", "Gamma"]);
      expect(api.wrongAccountRequests).toEqual([]);
    } finally {
      refetch.release();
    }
  });
});
