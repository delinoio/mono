// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import {
  formatCompactTokens,
  formatDecimal,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
} from "./format";
import { plural, registry, t } from "./i18n";
import { LanguageProvider, loadInitialLanguage } from "./language";
import type { Values } from "./operations";
import { Workspace } from "./workspace";

const korean: Record<string, string> =
  await import("../i18n/messages/ko.json").then((module) => module.default);
const german: Record<string, string> =
  await import("../i18n/messages/de.json").then((module) => module.default);
const japanese: Record<string, string> =
  await import("../i18n/messages/ja.json").then((module) => module.default);

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

async function open(requested: string[] = ["en"]) {
  const initial = await loadInitialLanguage(requested);
  return render(
    <LanguageProvider initial={initial}>
      <Console />
    </LanguageProvider>,
  );
}

function mockGateway(usageRecords: Values[] = [], credentials: Values[] = []) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, init) => {
    const { action } = JSON.parse(String(init?.body));
    const data =
      action === "identity.list"
        ? {
            Actor: "u",
            Users: [{ ID: "u" }],
            Workspaces: [{ ID: "w", Name: "Main" }],
            Permissions: { w: ["view"] },
          }
        : action === "usage.get"
          ? { Requests: 1234, Tokens: 5, MicroUSD: 1_500_000 }
          : action === "usage.list"
            ? usageRecords
            : action === "credential.list"
              ? credentials
              : [];
    return Response.json({ resultJson: JSON.stringify(data) });
  });
}

test("the menu lists every language by its native name and applies a selection", async () => {
  await open();
  const menu = screen.getByRole<HTMLSelectElement>("combobox", {
    name: "Language",
  });
  expect([...menu.options].map((option) => option.text)).toEqual(
    registry.locales.map((locale) => locale.label),
  );
  fireEvent.change(menu, { target: { value: "ko" } });
  expect(
    await screen.findByRole("heading", {
      name: korean["signIn.signInToDelinoGateway"],
    }),
  ).toBeTruthy();
  expect(document.documentElement.lang).toBe("ko");
  await waitFor(() =>
    expect(document.title).toBe(korean["signIn.delinoGatewayConsole"]),
  );
  expect(
    JSON.parse(localStorage.getItem("delino.language.selection")!).lang,
  ).toBe("ko");
});

test("the browser language selects the first language, and a stored one wins", async () => {
  await open(["ko-KR"]);
  const heading = korean["signIn.signInToDelinoGateway"];
  expect(screen.getByRole("heading", { name: heading })).toBeTruthy();
  cleanup();
  localStorage.setItem(
    "delino.language.selection",
    JSON.stringify({ lang: "en", generation: 1 }),
  );
  await open(["ko-KR"]);
  expect(
    screen.getByRole("heading", { name: "Sign in to Delino Gateway" }),
  ).toBeTruthy();
});

test("a selection translates an open page and keeps its data and route", async () => {
  mockGateway();
  sessionStorage.setItem("delino.gateway.session", "s");
  await open();
  expect(await screen.findByText("1,234")).toBeTruthy();
  // Each load of a page starts with the directory.
  const loads = () =>
    rs
      .mocked(fetch)
      .mock.calls.filter(([, init]) =>
        String(init?.body).includes('"identity.list"'),
      ).length;
  expect(loads()).toBe(1);
  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  expect(
    await screen.findByRole("heading", {
      level: 1,
      name: korean["overview.overview"],
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: korean["page.virtualKeys"] }),
  ).toBeTruthy();
  expect(screen.getByText("1,234")).toBeTruthy();
  await waitFor(() =>
    expect(document.title).toBe(`${korean["page.overview"]} · Delino Gateway`),
  );
  // The selection does not load the page again.
  expect(loads()).toBe(1);

  fireEvent.click(
    screen.getByRole("button", { name: korean["page.virtualKeys"] }),
  );
  expect(window.location.hash).toBe("#!/virtual-keys");
});

test("numbers, amounts and times use the selected language", async () => {
  await open(["de"]);
  expect(formatNumber(1234.5)).toBe("1.234,5");
  expect(formatDecimal(12.345, 1)).toBe("12,3");
  expect(formatMicroUSD(1_500_000)).toMatch(/^1,50\s\$$/u);
  expect(formatRelativeTime(new Date(Date.now() - 300_000).toISOString())).toBe(
    t("time.minutesAgo", { count: 5 }),
  );
  cleanup();
  await open(["en"]);
  expect(formatMicroUSD(1_500_000)).toBe("$1.50");
  expect(formatCompactTokens(1_500_000)).toBe("1.5M");
  expect(formatCompactTokens(12_345)).toBe("12K");
});

test.each([
  ["en", "1,234"],
  ["de", "1.234"],
  ["fr", "1\u202f234"],
])("Usage counts use the %s number format", async (lang, count) => {
  mockGateway(
    Array.from({ length: 1234 }, () => ({
      Model: "m",
      Basis: "unknown",
      MicroUSD: 0,
      Usage: { Input: 1, Output: 1 },
    })),
  );
  sessionStorage.setItem("delino.gateway.session", "s");
  window.history.replaceState(null, "", "#!/usage");
  await open([lang]);

  const label = await screen.findByText(t("common.requests"), {
    selector: ".kpi-label",
  });
  const card = label.closest("article")!;
  await waitFor(() =>
    expect(card.querySelector(".value")?.textContent).toBe(count),
  );
  expect(card.querySelector(".kpi-caption")?.textContent).toBe(
    t("usage.estimatedUnsettled", { unsettledCount: count }),
  );
  const recordsTab = t("usage.usageRecords", { count });
  expect(screen.getByRole("tab", { name: recordsTab }).textContent).toBe(
    recordsTab,
  );
});

test("the customer count caption is grammatical for one customer", async () => {
  // German "Über" takes the accusative here, and "Kunde" is a weak noun, so its
  // accusative singular is "Kunden". The text for 1 is not the plural by mistake.
  const captions = () =>
    [0, 1, 2].map((count) => plural("usage.acrossCustomer", count));
  await open(["de"]);
  expect(captions()).toEqual([
    "Über 0 Kunden",
    "Über 1 Kunden",
    "Über 2 Kunden",
  ]);
  cleanup();
  await open(["en"]);
  expect(captions()).toEqual([
    "Across 0 customers",
    "Across 1 customer",
    "Across 2 customers",
  ]);
});

test.each([
  ["ko", korean],
  ["ja", japanese],
] as const)(
  "the Overview endpoint comment uses the %s catalog",
  async (lang, catalog) => {
    mockGateway();
    sessionStorage.setItem("delino.gateway.session", "s");
    await open([lang]);
    const code = await waitFor(() => {
      const pre = document.querySelector(".code-block");
      expect(pre).not.toBeNull();
      return pre!;
    });
    expect(code.textContent).toContain("OPENAI_BASE_URL=");
    expect(code.textContent).toContain("OPENAI_API_KEY=<your-virtual-key>");
    expect(code.textContent?.split("\n").at(-1)).toBe(
      `# ${catalog["overview.useAnyConfiguredAliasAsModel"]}`,
    );
    cleanup();
    await open(["en"]);
  },
);

test.each([
  ["de", german, "1.001"],
  ["ko", korean, "1,001"],
] as const)(
  "the Provider keys cooldown count uses the %s number format",
  async (lang, catalog, formatted) => {
    const until = new Date(Date.now() + 3_600_000).toISOString();
    const credentials = Array.from({ length: 1001 }, (_, index) => ({
      Name: `cooling-${index}`,
      Provider: "openai",
      Status: {
        Mask: "********",
        LastAttempt: "2026-01-02T00:00:00Z",
        LastSuccess: "0001-01-01T00:00:00Z",
        Verified: true,
      },
      Block: { Reason: "throttled", Until: until },
    }));
    mockGateway([], credentials);
    sessionStorage.setItem("delino.gateway.session", "s");
    window.history.replaceState(null, "", "#!/provider-keys");
    await open(["en"]);
    await screen.findByRole("region", { name: "Provider keys table" });

    const value = (label: string) =>
      screen.getByText(label).closest("article")!.querySelector(".value")
        ?.textContent;
    const caption = (label: string) =>
      screen.getByText(label).closest("article")!.querySelector(".kpi-caption")
        ?.textContent;
    expect(value("Registered keys")).toBe("1,001");
    expect(screen.getByText("1,001 credentials")).toBeTruthy();
    expect(caption("Active credentials")).toBe("1,001 cooling down");

    fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
      target: { value: lang },
    });
    await screen.findByText(catalog["providerKeys.registeredKeys"]);
    expect(value(catalog["providerKeys.registeredKeys"])).toBe(formatted);
    expect(
      screen.getByText(
        catalog["providerKeys.credentials.other"].replace("{count}", formatted),
      ),
    ).toBeTruthy();
    expect(caption(catalog["providerKeys.activeCredentials"])).toBe(
      catalog["providerKeys.coolingDown"].replace("{coolingCount}", formatted),
    );
    cleanup();
    localStorage.clear();
    window.history.replaceState(null, "", "/");
    await open(["en"]);
  },
  15_000,
);

test("a page without a language provider is in English and has no menu", () => {
  mockGateway();
  render(
    <Workspace session={{ ID: "s" }} onReset={() => {}} onSignOut={() => {}} />,
  );
  expect(screen.getByRole("heading", { level: 1 }).textContent).toBe(
    "Overview",
  );
  expect(screen.queryByRole("combobox", { name: "Language" })).toBeNull();
});
