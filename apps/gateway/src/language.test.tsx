// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import englishMessages from "../i18n/messages/en.json";
import frenchMessages from "../i18n/messages/fr.json";
import germanMessages from "../i18n/messages/de.json";
import japaneseMessages from "../i18n/messages/ja.json";
import koreanMessages from "../i18n/messages/ko.json";
import { Console } from "./console";
import {
  formatCompactTokens,
  formatDateShortWithYear,
  formatDecimal,
  formatMicroUSD,
  formatNumber,
  formatPerMillionUSD,
  formatRelativeTime,
} from "./format";
import { plural, registry, t } from "./i18n";
import { LanguageProvider, loadInitialLanguage } from "./language";
import type { Values } from "./operations";
import { Workspace } from "./workspace";

const korean: Record<string, string> = koreanMessages;
const german: Record<string, string> = germanMessages;
const japanese: Record<string, string> = japaneseMessages;
const english: Record<string, string> = englishMessages;
const french: Record<string, string> = frenchMessages;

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

function mockGateway(
  usageRecords: Values[] = [],
  credentials: Values[] = [],
  models: Values[] = [],
  responses: Values = {},
) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, init) => {
    const { action } = JSON.parse(String(init?.body));
    const data =
      action in responses
        ? responses[action]
        : action === "identity.list"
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
                : action === "model.list"
                  ? models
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
  ["en", english, "1,001"],
  ["de", german, "1.001"],
] as const)(
  "the Overview and Access summaries use the %s number format",
  async (lang, catalog, formatted) => {
    const workspaces = Array.from({ length: 1001 }, (_, index) => ({
      ID: `w${index}`,
      Name: `Workspace ${index}`,
    }));
    const providers = Array.from({ length: 1001 }, (_, index) => ({
      Name: `mock-${index}`,
      Mock: true,
    }));
    const credentials = Array.from({ length: 1001 }, (_, index) => ({
      ID: `c${index}`,
      Provider: "openai",
      Status: {
        LastAttempt: "2026-01-02T00:00:00Z",
        Verified: true,
      },
    }));
    mockGateway([], [], [], {
      "identity.list": {
        Actor: "u",
        Users: [{ ID: "u" }],
        Workspaces: workspaces,
        Permissions: Object.fromEntries(
          workspaces.map((workspace) => [workspace.ID, ["view"]]),
        ),
      },
      "provider.list": providers,
      "credential.list": credentials,
      "usage.get": { Requests: 1001, Tokens: 0, MicroUSD: 0 },
    });
    sessionStorage.setItem("delino.gateway.session", "s");
    await open([lang]);

    expect(
      await screen.findByText(
        catalog["overview.configuredMock"]
          .replace("{total}", formatted)
          .replace("{mocks}", formatted),
      ),
    ).toBeTruthy();
    expect(
      screen.getByText(
        catalog["overview.activeCredentialsCount.other"].replace(
          "{count}",
          formatted,
        ),
      ),
    ).toBeTruthy();
    expect(
      screen.getByText(
        catalog["overview.recorded"].replace("{requests}", formatted),
      ),
    ).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", { name: catalog["page.access"] }),
    );
    await screen.findByRole("heading", {
      level: 1,
      name: catalog["access.access"],
    });
    fireEvent.click(
      screen.getByRole("tab", { name: catalog["access.orgAndWorkspaces"] }),
    );
    expect(
      await screen.findByRole("heading", {
        level: 2,
        name: catalog["access.workspaces"].replace("{count}", formatted),
      }),
    ).toBeTruthy();
    cleanup();
    localStorage.clear();
    window.history.replaceState(null, "", "/");
    await open(["en"]);
  },
  15_000,
);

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

test.each([
  ["en", english, "14,999"],
  ["de", german, "14.999"],
  ["fr", french, "14\u202f999"],
  ["ja", japanese, "14,999"],
] as const)(
  "the model inspector formats numbers and dates with the %s locale",
  async (lang, catalog, formatted) => {
    const retiresAt = "2027-03-01T12:34:56Z";
    const modelId = "14999";
    const inputUsd = "0.000003";
    const outputUsd = "0.000015";
    mockGateway(
      [],
      [],
      [
        {
          Provider: "manual",
          ID: modelId,
          Context: 14999,
          InputUSD: inputUsd,
          OutputUSD: outputUsd,
          RetiresAt: retiresAt,
          Stale: false,
        },
      ],
    );
    sessionStorage.setItem("delino.gateway.session", "s");
    window.history.replaceState(null, "", "#!/models");
    await open(["en"]);
    await screen.findByRole("region", { name: "Models table" });
    if (lang !== "en") {
      fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
        target: { value: lang },
      });
      await screen.findByRole("region", {
        name: catalog["models.modelsTable"],
      });
    }

    const row = screen
      .getByText(modelId, { selector: "tbody .cell-strong" })
      .closest("tr")!;
    const catalogDate = formatDateShortWithYear(retiresAt);
    const cells = Array.from(
      row.querySelectorAll("td"),
      (cell) => cell.textContent,
    );
    expect(cells[3]).toBe(formatted);
    expect(cells[4]).toBe(formatPerMillionUSD(inputUsd));
    expect(cells[5]).toBe(formatPerMillionUSD(outputUsd));
    expect(row.textContent).toContain(
      catalog["models.retires"].replace("{retiresAt}", catalogDate),
    );

    fireEvent.click(
      within(row).getByRole("button", {
        name: catalog["models.inspect"]
          .replace("{id}", modelId)
          .replace("{provider}", "manual"),
      }),
    );
    const dialogElement = screen.getByRole("dialog");
    const dialog = within(dialogElement);
    const field = (key: string) => {
      const term = Array.from(dialogElement.querySelectorAll("dt")).find(
        (item) => item.textContent === key,
      );
      return term?.nextElementSibling?.textContent ?? null;
    };
    expect(field("Context")).toBe(formatted);
    expect(field("InputUSD")).toBe(formatPerMillionUSD(inputUsd));
    expect(field("OutputUSD")).toBe(formatPerMillionUSD(outputUsd));
    expect(field("ID")).toBe(modelId);
    expect(field("RetiresAt")).toBe(catalogDate);
    expect(dialog.queryByText(retiresAt)).toBeNull();
    expect(
      JSON.parse(
        dialogElement.querySelector(".raw-details pre")?.textContent ?? "",
      ),
    ).toMatchObject({
      ID: modelId,
      Context: 14999,
      InputUSD: inputUsd,
      OutputUSD: outputUsd,
      RetiresAt: retiresAt,
    });
    cleanup();
    localStorage.clear();
    window.history.replaceState(null, "", "/");
    await open(["en"]);
  },
  15_000,
);

test.each([
  ["fr", "13,99"],
  ["de", "13,99"],
  ["es", "13,99"],
  ["en", "13.99"],
  ["ko", "13.99"],
] as const)(
  "the account fee accepts the subscription price as displayed in %s",
  async (lang, price) => {
    mockGateway([], [], [], {
      "identity.list": {
        Actor: "u",
        Users: [{ ID: "u" }],
        Workspaces: [{ ID: "w", Name: "Main" }],
        Permissions: { w: ["view", "use", "manage", "manage_keys"] },
      },
      "account.usage": { Accounts: [], Pools: [] },
      "pool.list": [],
      "provider.list": [],
      "catalog.search": [
        {
          ID: "opencode-go",
          Name: "OpenCode Go",
          Kind: "subscription",
          Service: "opencode-go",
          BaseURL: "https://opencode.ai/go",
          KeyURL: "https://opencode.ai/console",
          Plans: [{ Name: "Go", FeeUSD: "13.99" }],
        },
      ],
      "account.connect": { Replaced: false },
    });
    sessionStorage.setItem("delino.gateway.session", "s");
    window.history.replaceState(null, "", "#!/accounts");
    await open([lang]);
    fireEvent.click(
      await screen.findByRole("button", {
        name: t("accounts.connectAccountNew"),
      }),
    );
    await screen.findByRole("option", { name: "OpenCode Go" });
    fireEvent.change(screen.getByLabelText(t("accounts.fieldService")), {
      target: { value: "opencode-go" },
    });
    fireEvent.click(screen.getByText(t("accounts.optionalPlanFeeAndRenewal")));
    const plan = screen.getByLabelText<HTMLSelectElement>(
      t("accounts.planOptional"),
    );
    const option = Array.from(plan.options).find(
      (item) => item.value === "Go",
    )!;
    const displayed = option.textContent!.match(/\d+(?:[.,]\d+)?/)![0];
    expect(displayed).toBe(price);
    const fee = screen.getByLabelText<HTMLInputElement>(
      t("accounts.feePerCycleInUsd"),
    );
    fireEvent.change(fee, { target: { value: displayed } });
    expect(fee.validity.valid).toBe(true);
    fireEvent.change(plan, { target: { value: "Go" } });
    fireEvent.change(screen.getByLabelText(t("accounts.fieldName")), {
      target: { value: "go-1" },
    });
    fireEvent.change(screen.getByLabelText(t("accounts.fieldPool")), {
      target: { value: "coding-pool" },
    });
    fireEvent.change(screen.getByLabelText(t("common.key")), {
      target: { value: "subscription-key" },
    });
    fireEvent.click(screen.getByLabelText(t("accounts.thisIsMyOwnAccount")));
    fireEvent.submit(fee.closest("form")!);
    await waitFor(() => {
      const connect = rs
        .mocked(globalThis.fetch)
        .mock.calls.map(([, init]) => JSON.parse(String(init?.body)))
        .find(({ action }) => action === "account.connect");
      expect(connect && JSON.parse(connect.inputJson)).toMatchObject({
        Service: "opencode-go",
        Plan: { Name: "Go", FeeUSD: "13.99" },
      });
    });
    cleanup();
    localStorage.clear();
    window.history.replaceState(null, "", "/");
    await open(["en"]);
  },
);

const routeWeights = [12340, 12341, 12342, 12343];

test.each(registry.locales.map(({ lang }) => [lang] as const))(
  "the Policies queue deadline and Aliases route weights use the %s number format",
  async (lang) => {
    const localize = (value: number) =>
      new Intl.NumberFormat(lang).format(value);
    const routes = routeWeights.map((Weight, index) => ({
      Provider: "p",
      Key: "",
      Model: `m${index}`,
      Priority: 0,
      KeyPriority: 0,
      Weight,
    }));
    mockGateway([], [], [], {
      "identity.list": {
        Actor: "u",
        Users: [{ ID: "u" }],
        Workspaces: [{ ID: "w", Name: "Main" }],
        Permissions: { w: ["view", "manage", "manage_keys", "use"] },
      },
      "policy.get": {
        Limits: { Requests: 12345 },
        Queue: { Enabled: true, Depth: 12345, MaxWaitSeconds: 12345 },
      },
      "alias.list": [{ Name: "coding", Routes: routes }],
    });
    sessionStorage.setItem("delino.gateway.session", "s");
    window.history.replaceState(null, "", "#!/policies");
    await open([lang]);

    await screen.findByRole("heading", {
      level: 1,
      name: t("policies.policies"),
    });
    const queueRow = (label: string) =>
      screen.getByText(label).nextElementSibling as HTMLElement;
    const depth = queueRow(t("policies.maxQueueDepth")).textContent;
    const deadline = queueRow(t("policies.queueDeadline")).textContent;
    const cap = screen
      .getByText(t("field.requestCap"))
      .closest(".stat-tile")!
      .querySelector(".stat-tile-value")?.textContent;
    expect(depth).toBe(plural("policies.requests", 12345));
    expect(depth).toContain(localize(12345));
    expect(cap).toBe(depth);
    expect(deadline).toBe(t("policies.s", { maxWaitSeconds: localize(12345) }));

    fireEvent.click(screen.getByRole("button", { name: t("page.aliases") }));
    const list = await screen.findByRole("list", {
      name: t("aliases.routesFor", { name: "coding" }),
    });
    const weights = within(list)
      .getAllByRole("listitem")
      .map((step) => step.querySelector(".badge")!.textContent);
    const expectedWeights = routeWeights.map((weight) =>
      t("aliases.weight", { weight: localize(weight) }),
    );
    expect(weights).toEqual(expectedWeights);

    fireEvent.click(
      screen.getByRole("button", {
        name: t("aliases.editAlias", { name: "coding" }),
      }),
    );
    const dialog = within(screen.getByRole("dialog"));
    expect(
      dialog
        .getAllByRole("group")
        .map((card) => card.querySelector(".badge")!.textContent),
    ).toEqual(expectedWeights);
    expect(
      dialog.getByRole("group", {
        name: t("aliasForm.weightedCandidate", {
          tier: localize(1),
          candidate: localize(1),
          weight: localize(routeWeights[0]),
        }),
      }),
    ).toBeTruthy();
    cleanup();
    localStorage.clear();
    window.history.replaceState(null, "", "/");
    await open(["en"]);
  },
  30_000,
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
