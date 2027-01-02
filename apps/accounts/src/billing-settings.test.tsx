// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  calls,
  changeRoleAndRefetch,
  click,
  openTab,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";

setupBillingTest();

const deferrals = createDeferralRegistry();

afterEach(async () => {
  deferrals.releaseAll();
  await settle(0);
});

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

function tabbableElements() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

describe("settings", () => {
  test("shows a queued automatic top-up as monthly cap usage", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.autoTopUp = {
      ...account.autoTopUp,
      monthToDateUsdMicros: 25_000_000n,
    };
    await renderAccount(ADMIN, { api });
    await openTab("Settings");

    expect(
      (await screen.findByText("Monthly cap usage")).nextSibling?.textContent,
    ).toBe("25,000 credits");
    expect(
      screen.getByText(/Automatic top-ups in progress count toward the cap\./),
    ).toBeTruthy();
    expect(screen.queryByText("Charged this month")).toBeNull();
  });

  test("tells the accepted amount syntax on every amount field", async () => {
    await renderAccount(ADMIN);
    await openTab("Settings");
    await screen.findByRole("textbox", { name: "Threshold (credits)" });
    const syntax = (example: string) =>
      new RegExp(`Enter credits in multiples of 10, for example ${example}\\.`);
    // The fields show the guidance while automatic top-up is off ...
    for (const [name, example] of [
      ["Threshold (credits)", "25,000"],
      ["Top-up amount (credits)", "25,000"],
      ["Monthly cap (credits)", "10,000,000"],
      ["Alert threshold (credits)", "25,000"],
    ] as const) {
      expect(
        screen.getByRole("textbox", { name, description: syntax(example) }),
      ).toBeTruthy();
    }
    // ... and keep it next to the limits once it is on.
    await click(screen.getByRole("switch", { name: "Automatic top-up" }));
    expect(
      screen.getByRole("textbox", {
        name: "Top-up amount (credits)",
        description: new RegExp(
          `25,000 credits to 10,000,000 credits\\. 1,000 credits cost 1 USD before tax\\. ${syntax("25,000").source}`,
        ),
      }),
    ).toBeTruthy();
  });

  test("clears each automatic top-up error when its value becomes valid", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const invalid = () =>
      [threshold, amount, cap].map(
        (field) => field.getAttribute("aria-invalid") === "true",
      );
    await click(
      within(form).getByRole("button", { name: "Save Automatic top-up" }),
    );
    expect(invalid()).toEqual([true, true, true]);

    await type(threshold, "10000");
    expect(invalid()).toEqual([false, true, true]);
    await type(amount, "25000");
    expect(invalid()).toEqual([false, false, true]);
    // A rejected field that is still wrong explains its current value.
    await type(cap, "10000");
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter at least the top-up amount \(25,000\)\./,
      }),
    ).toBe(cap);
    await type(cap, "50000");
    expect(invalid()).toEqual([false, false, false]);
    expect(within(form).queryByText("Enter an amount.")).toBeNull();
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
  });

  test.each([
    { language: "en", messages: en },
    { language: "de", messages: de },
  ] as const)(
    "suggests the monthly cap example when its amount format is invalid ($language)",
    async ({ language, messages }) => {
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: language, generation: 1 }),
      );
      const api = createFakeApi();
      api.userId = OWNER;
      api.accountPreferences.language = language;
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.autoTopUp = {
        ...account.autoTopUp,
        enabled: true,
        thresholdUsdMicros: 10_000_000n,
        amountUsdMicros: 10_000_000_000n,
        monthlyCapUsdMicros: 10_000_000_000n,
      };
      await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api });
      await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
      await settle();
      const navigation = await screen.findByRole("navigation", {
        name: messages["nav.accountsNavigation"],
      });
      await click(
        await within(navigation).findByRole("link", {
          name: messages["billingAccount.tab.settings"],
        }),
      );
      const form = await screen.findByRole("form", {
        name: messages["autoTopUp.title"],
      });
      const threshold = within(form).getByRole("textbox", {
        name: messages["autoTopUp.threshold"],
      });
      const amount = within(form).getByRole("textbox", {
        name: messages["autoTopUp.amount"],
      });
      const cap = within(form).getByRole("textbox", {
        name: messages["autoTopUp.monthlyCap"],
      });
      const save = within(form).getByRole("button", {
        name: `${messages["common.save"]} ${messages["autoTopUp.title"]}`,
      });
      await type(threshold, "10,000");
      await type(amount, "10,000,000");
      await type(cap, "10.000.000");
      await click(save);
      expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
      expect(cap.getAttribute("aria-invalid")).toBe("true");
      const message = messages["validation.amountInvalid"];
      expect(within(form).getByText(message, { exact: true })).toBeTruthy();
      const groupedExample = /\d{1,3}(?:,\d{3})+/;
      const errorExample = message.match(groupedExample)?.[0];
      const description = (cap.getAttribute("aria-describedby") ?? "")
        .split(/\s+/)
        .map((id) => document.getElementById(id)?.textContent ?? "")
        .join(" ");
      const hintExample = description.match(groupedExample)?.[0];
      expect(errorExample).toBe("10,000,000");
      expect(hintExample).toBe(errorExample);
      await type(cap, errorExample!);
      expect(cap.getAttribute("aria-invalid")).not.toBe("true");
      await type(cap, "10.000.000");
      await type(cap, hintExample!);
      expect(cap.getAttribute("aria-invalid")).not.toBe("true");
      expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    },
  );

  test("checks the automatic top-up minimums and the required cap before saving", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const save = within(form).getByRole("button", {
      name: "Save Automatic top-up",
    });
    await type(threshold, "9990");
    await type(amount, "24990");
    await click(save);
    expect(
      within(form).getByRole("textbox", {
        name: "Threshold (credits)",
        description: /Enter at least 10,000\./,
      }),
    ).toBe(threshold);
    expect(
      within(form).getByRole("textbox", {
        name: "Top-up amount (credits)",
        description: /Enter at least 25,000\./,
      }),
    ).toBe(amount);
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter an amount\./,
      }),
    ).toBe(cap);
    await type(threshold, "10000");
    await type(amount, "50000");
    await type(cap, "40000");
    await click(save);
    expect(
      within(form).getByRole("textbox", {
        name: "Monthly cap (credits)",
        description: /Enter at least the top-up amount \(50,000\)\./,
      }),
    ).toBe(cap);
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(cap, "200000");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          thresholdUsdMicros: 10_000_000n,
          amountUsdMicros: 50_000_000n,
          monthlyCapUsdMicros: 200_000_000n,
        }),
      }),
    ]);
  });

  test("a refetch that changes only the read-only counters keeps the unsaved automatic top-up draft", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const amount = await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    await type(amount, "75000");
    expect(screen.getByText("Monthly cap usage").nextSibling?.textContent).toBe(
      "0 credits",
    );
    const fake = api.accounts.get(ACCOUNT_ID)!;
    fake.autoTopUp = {
      ...fake.autoTopUp,
      monthToDateUsdMicros: 30_000_000n,
      consecutiveFailures: 1,
    };
    const before = calls(api, "GetAutoTopUpSettings").length;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle(60);
    expect(calls(api, "GetAutoTopUpSettings").length).toBeGreaterThan(before);
    expect(screen.getByText("Monthly cap usage").nextSibling?.textContent).toBe(
      "30,000 credits",
    );
    expect(
      screen.getByText("Failed top-ups in a row").nextSibling?.textContent,
    ).toBe("1");
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("75000");
  });

  test("a refetch that changes a saved editable value resets the automatic top-up form", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    const amount = await screen.findByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    await type(amount, "75000");
    const fake = api.accounts.get(ACCOUNT_ID)!;
    fake.autoTopUp = { ...fake.autoTopUp, amountUsdMicros: 40_000_000n };
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle(60);
    expect(
      (
        screen.getByRole("textbox", {
          name: "Top-up amount (credits)",
        }) as HTMLInputElement
      ).value,
    ).toBe("40000");
  });

  test("rejects an enabled automatic top-up amount above $10,000 without a request", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const form = threshold.closest("form")!;
    const save = within(form).getByRole("button", {
      name: "Save Automatic top-up",
    });
    await type(threshold, "10000");
    await type(amount, "15000000");
    await type(cap, "20000000");
    await click(save);
    expect(screen.getByText("Enter at most 10,000,000.")).toBeTruthy();
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(amount, "10000000");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          enabled: true,
          amountUsdMicros: 10_000_000_000n,
          monthlyCapUsdMicros: 20_000_000_000n,
        }),
      }),
    ]);
  });

  test("reveals and focuses an invalid automatic top-up amount after saving", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    }) as HTMLInputElement;
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const scrollIntoView = rs.fn();
    amount.scrollIntoView = scrollIntoView;
    await type(threshold, "10000");
    await type(amount, "10000010");
    await type(cap, "20000000");

    await click(
      within(threshold.closest("form")!).getByRole("button", {
        name: "Save Automatic top-up",
      }),
    );

    expect(amount.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(amount);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "center" });
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
  });

  test("rejects an automatic top-up threshold and monthly cap above the int64 bound without a request", async () => {
    const { api } = await renderAccount(ADMIN);
    await openTab("Settings");
    await click(
      await screen.findByRole("switch", { name: "Automatic top-up" }),
    );
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    });
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    });
    const cap = screen.getByRole("textbox", { name: "Monthly cap (credits)" });
    const save = within(threshold.closest("form")!).getByRole("button", {
      name: "Save Automatic top-up",
    });
    await type(threshold, "99999999999999000");
    await type(amount, "25000");
    await type(cap, "99999999999999000");
    await click(save);
    expect(
      screen.getAllByText("Enter at most 9,223,372,036,854,770."),
    ).toHaveLength(2);
    expect(calls(api, "UpdateAutoTopUpSettings")).toHaveLength(0);
    await type(threshold, "9223372036854770");
    await type(cap, "9223372036854770");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAutoTopUpSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          thresholdUsdMicros: 9_223_372_036_854_770_000n,
          monthlyCapUsdMicros: 9_223_372_036_854_770_000n,
        }),
      }),
    ]);
  });

  test("rejects an alert threshold above the int64 bound without a request", async () => {
    const api = createFakeApi();
    await renderAccount(undefined, { api });
    await openTab("Settings");
    const input = await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    });
    const save = within(input.closest("form")!).getByRole("button", {
      name: "Save Low-balance alert",
    });
    await type(input, "9223372036854780");
    await click(save);
    expect(
      screen.getByText("Enter at most 9,223,372,036,854,770."),
    ).toBeTruthy();
    expect(calls(api, "UpdateAlertSettings")).toHaveLength(0);
  });

  test("saves the low-balance alert threshold from $0 with the $10 default", async () => {
    const api = createFakeApi();
    await renderAccount(undefined, { api });
    await openTab("Settings");
    const input = await screen.findByRole("textbox", {
      name: "Alert threshold (credits)",
    });
    expect((input as HTMLInputElement).value).toBe("10000");
    const save = within(input.closest("form")!).getByRole("button", {
      name: "Save Low-balance alert",
    });
    await type(input, "-1");
    await click(save);
    expect(
      screen.getByText("Enter a credit amount, for example 10,000,000."),
    ).toBeTruthy();
    await type(input, "0");
    await click(save);
    await settle(60);
    expect(calls(api, "UpdateAlertSettings")).toEqual([
      expect.objectContaining({
        settings: expect.objectContaining({
          lowBalanceThresholdUsdMicros: 0n,
        }),
      }),
    ]);
  });

  test("restores keyboard focus to the failed settings form after a save fails", async () => {
    const api = createFakeApi();
    await renderAccount(OWNER, { api });
    await openTab("Settings");
    const cases = [
      { name: "Name", method: "UpdateBillingAccount" },
      { name: "Automatic top-up", method: "UpdateAutoTopUpSettings" },
      { name: "Low-balance alert", method: "UpdateAlertSettings" },
    ] as const;
    for (const { name, method } of cases) {
      const form = await screen.findByRole("form", { name });
      const save = within(form).getByRole("button", {
        name: `Save ${name}`,
      }) as HTMLButtonElement;
      await act(async () => save.focus());
      const deferred = deferrals.deferNextCall(api, method);
      await act(async () => {
        // A browser activates a focused button with Enter by dispatching click.
        fireEvent.keyDown(save, { key: "Enter" });
        fireEvent.click(save);
      });
      expect(calls(api, method)).toHaveLength(1);
      expect(save.disabled).toBe(true);
      // A browser drops focus to the page body when the focused button
      // becomes disabled; happy-dom keeps focus on the button.
      await act(async () => {
        const other = document.createElement("button");
        document.body.append(other);
        other.focus();
        other.remove();
      });
      expect(document.activeElement).toBe(document.body);
      deferred.fail(new ConnectError("internal", Code.Internal));
      await settle(60);
      expect(within(form).getByRole("alert")).toBeTruthy();
      expect(save.disabled).toBe(false);
      expect(form.contains(document.activeElement)).toBe(true);
      await pressTab();
      expect(document.activeElement).toBe(save);
    }
  });

  test("keeps the user's focus when another control is focused during a failed save", async () => {
    const api = createFakeApi();
    await renderAccount(OWNER, { api });
    await openTab("Settings");
    const form = await screen.findByRole("form", { name: "Name" });
    const save = within(form).getByRole("button", {
      name: "Save Name",
    }) as HTMLButtonElement;
    const other = screen.getByRole("switch", { name: "Automatic top-up" });
    await act(async () => save.focus());
    const deferred = deferrals.deferNextCall(api, "UpdateBillingAccount");
    await act(async () => {
      fireEvent.keyDown(save, { key: "Enter" });
      fireEvent.click(save);
    });
    await act(async () => other.focus());
    deferred.fail(new ConnectError("internal", Code.Internal));
    await settle(60);
    expect(document.activeElement).toBe(other);
  });

  test("a viewer does not see submission errors from drafts they cannot edit", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    await renderAccount(OWNER, { api });
    await openTab("Settings");

    const name = screen.getByRole("textbox", {
      name: "Billing account name",
    }) as HTMLInputElement;
    const topUp = screen.getByRole("switch", { name: "Automatic top-up" });
    const threshold = screen.getByRole("textbox", {
      name: "Threshold (credits)",
    }) as HTMLInputElement;
    const amount = screen.getByRole("textbox", {
      name: "Top-up amount (credits)",
    }) as HTMLInputElement;
    const cap = screen.getByRole("textbox", {
      name: "Monthly cap (credits)",
    }) as HTMLInputElement;
    const alert = screen.getByRole("textbox", {
      name: "Alert threshold (credits)",
    }) as HTMLInputElement;

    await type(name, "Acme Labs");
    await click(topUp);
    await type(threshold, "20000");
    await type(amount, "50000");
    await type(cap, "200000");
    await type(alert, "42000");

    const failure = new ConnectError("internal", Code.Internal);
    api.failNext.set("UpdateBillingAccount", failure);
    api.failNext.set("UpdateAutoTopUpSettings", failure);
    api.failNext.set("UpdateAlertSettings", failure);
    for (const [field, saveName] of [
      [name, "Save Name"],
      [threshold, "Save Automatic top-up"],
      [alert, "Save Low-balance alert"],
    ] as const) {
      await click(
        within(field.closest("form")!).getByRole("button", { name: saveName }),
      );
      await settle(60);
    }
    expect(
      screen.getAllByText("Something went wrong. Try again."),
    ).toHaveLength(3);
    expect(name.value).toBe("Acme Labs");
    expect(alert.value).toBe("42000");

    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.VIEWER);

    expect(screen.getByText("Your role: Viewer")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Save / })).toBeNull();
    expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
    expect(name.disabled).toBe(true);
    expect(name.value).toBe("Acme Robotics");
    expect(topUp.getAttribute("aria-checked")).toBe("false");
    expect(threshold.value).toBe("");
    expect(amount.value).toBe("");
    expect(cap.value).toBe("");
    expect(alert.value).toBe("10000");
    expect(
      screen.getAllByText("Only owners and admins can change these settings.")
        .length,
    ).toBe(3);

    await changeRoleAndRefetch(api, OWNER, BillingAccountRole.OWNER);

    expect(name.value).toBe("Acme Labs");
    expect(topUp.getAttribute("aria-checked")).toBe("true");
    expect(threshold.value).toBe("20000");
    expect(amount.value).toBe("50000");
    expect(cap.value).toBe("200000");
    expect(alert.value).toBe("42000");
  });

  test("a viewer sees the settings read-only", async () => {
    await renderAccount(VIEWER);
    await openTab("Settings");
    const threshold = await screen.findByRole("textbox", {
      name: "Threshold (credits)",
    });
    expect((threshold as HTMLInputElement).disabled).toBe(true);
    expect(
      (
        screen.getByRole("textbox", {
          name: "Alert threshold (credits)",
        }) as HTMLInputElement
      ).disabled,
    ).toBe(true);
    expect(screen.queryByRole("button", { name: /^Save / })).toBeNull();
    expect(
      screen.getAllByText("Only owners and admins can change these settings.")
        .length,
    ).toBe(3);
  });
});
