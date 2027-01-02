// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  formatMoney,
  formatRenewal,
  formatWait,
  percentLeft,
} from "./accounts";
import { Console } from "./console";
import { source } from "./i18n";
import { LanguageProvider } from "./language";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  rs.useRealTimers();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.localStorage.clear();
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const minute = 60_000;
// Half a minute keeps each rounded time stable while a test runs.
const after = (minutes: number) =>
  new Date(Date.now() + minutes * minute - minute / 2).toISOString();

function details(more: Values = {}): Values {
  return {
    Plan: null,
    Windows: [],
    FeeUSD: null,
    RenewsAt: null,
    ExpiresAt: null,
    ListValueUSD: "0",
    UnpricedRequests: 0,
    ...more,
  };
}

function account(Key: string, more: Values = {}): Values {
  return {
    Key,
    Owner: "me",
    Providers: ["opencode-go", "opencode-go-anthropic"],
    Pools: ["coding-pool"],
    Status: "active",
    Until: null,
    IdleDays: 0,
    Details: details(),
    ...more,
  };
}

function plan(
  Kind: string,
  PercentUsed: number | null,
  ResetsAt: string,
  Source = "official",
) {
  return { Kind, PercentUsed, ResetsAt, Source };
}

const pool = { Name: "coding-pool", Owner: "me", Strategy: "reset_soonest" };
const presets = [
  {
    ID: "opencode-go",
    Name: "OpenCode Go",
    Kind: "subscription",
    Service: "opencode-go",
    BaseURL: "https://opencode.ai/go/openai",
    KeyURL: "https://opencode.ai/console",
    Plans: [{ Name: "Go", FeeUSD: "10" }],
    References: { Policy: "https://opencode.ai/terms" },
  },
  {
    ID: "opencode-go-anthropic",
    Name: "OpenCode Go (Anthropic API)",
    Kind: "subscription",
    Service: "opencode-go",
    BaseURL: "https://opencode.ai/go/anthropic",
    KeyURL: "https://opencode.ai/console",
  },
  {
    ID: "kimi-code",
    Name: "Kimi Code",
    Kind: "subscription",
    BaseURL: "https://api.kimi.ai/coding",
    KeyURL: "https://www.kimi.ai/code/console",
    References: {
      Policy:
        "https://www.kimi.com/code/docs/en/kimi-code/community-guidelines.html",
    },
  },
  {
    ID: "openai",
    Name: "OpenAI",
    Kind: "metered",
    KeyURL: "https://platform.openai.com/api-keys",
  },
  { ID: "other", Name: "Other" },
];

function prepareAccounts(responses: Values, permissions?: string[]) {
  const calls: { action: string; input: Values }[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "me",
      Users: [
        { ID: "me", Email: "me@example.org" },
        { ID: "bob", Email: "bob@example.org" },
      ],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: {
        w: permissions ?? ["view", "use", "manage", "manage_keys"],
      },
    },
    "provider.list": presets.map(({ ID, BaseURL }) => ({ Name: ID, BaseURL })),
    "catalog.search": presets,
    "pool.list": [],
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, input: JSON.parse(inputJson) });
    const result = await results[action];
    if (result instanceof Response) return result.clone();
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/accounts");
  return { calls, results };
}

function openAccounts(responses: Values, permissions?: string[]) {
  const prepared = prepareAccounts(responses, permissions);
  render(
    <LanguageProvider initial={{ lang: "en", messages: source }}>
      <Console />
    </LanguageProvider>,
  );
  return prepared;
}

const button = (name: string) => screen.getByRole("button", { name });
const enter = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
const card = (label: string) =>
  screen.getByText(label).closest("article")!.textContent;
const row = (name: string) =>
  screen.getByRole("heading", { name }).closest("li")!;
const sent = (calls: { action: string; input: Values }[], action: string) =>
  calls.filter((call) => call.action === action).map((call) => call.input);
/** Moves focus to the next tab stop, as a browser handles the Tab key. */
function pressTab() {
  const focusable = Array.from(
    document.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  ).filter((element) => element.tabIndex >= 0);
  const index = focusable.indexOf(document.activeElement as HTMLElement);
  expect(index).toBeGreaterThan(-1);
  const next = focusable[index + 1];
  expect(next).toBeTruthy();
  next.focus();
}

// The plan cycle dates of these accounts must stay in the future. The console
// shows "now" for a past reset and a weekday for one in the next six days, so
// a near date makes the page test fail when the real clock reaches it.
const four = [
  account("glm-1", {
    Providers: ["kimi-code"],
    IdleDays: 9,
    Details: details({
      Windows: [plan("five_hour", 10.4, after(270), "estimated")],
    }),
  }),
  account("go-1", {
    Details: details({
      FeeUSD: "10",
      RenewsAt: "2099-01-04T12:00:00Z",
      ListValueUSD: "61.5",
      Windows: [
        plan("weekly", 29, after(3 * 24 * 60)),
        plan("five_hour", 62, after(220)),
        plan("monthly", null, "2099-01-04T12:00:00Z", "estimated"),
      ],
    }),
  }),
  account("go-2", {
    Status: "waiting_for_reset",
    Until: after(72),
    Details: details({
      FeeUSD: "10",
      RenewsAt: "2099-01-11T12:00:00Z",
      ListValueUSD: "12.5",
      Windows: [plan("five_hour", 100, after(72))],
    }),
  }),
  account("kimi-1", {
    Providers: ["kimi-code"],
    Status: "reconnect_needed",
  }),
];

test("Accounts identifies the requests missing from a partial list value", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [
        account("mixed-prices", {
          Pools: [],
          Details: details({
            FeeUSD: "10",
            ListValueUSD: "20",
            UnpricedRequests: 3,
          }),
        }),
      ],
    },
  });

  await screen.findByRole("heading", { name: "mixed-prices" });
  const mixed = within(row("mixed-prices"));
  mixed.getByText("$20 (partial) used of $10 paid");
  mixed.getByText("3 requests without a list price");
  expect(card("Used vs. paid")).toBe(
    "Used vs. paid$20 (partial) / $102.0× at list price in the last 30 days (partial) · 3 requests without a list price",
  );
});

test("Accounts reports unpriced requests when the list value is unavailable", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [
        account("no-prices", {
          Pools: [],
          Details: details({
            FeeUSD: "10",
            ListValueUSD: null,
            UnpricedRequests: 1,
          }),
        }),
      ],
    },
  });

  await screen.findByRole("heading", { name: "no-prices" });
  const unpriced = within(row("no-prices"));
  unpriced.getByText("No list price for this usage");
  unpriced.getByText("1 request without a list price");
  expect(card("Used vs. paid")).toBe(
    "Used vs. paid—No account has a known fee and list value",
  );
});

test.each([
  ["20", "$20 (partial) used of $10 paid"],
  [null, "No list price for this usage"],
])(
  "Accounts reports unpriced requests while reconnecting an account with list value %s",
  async (ListValueUSD, usage) => {
    openAccounts({
      "account.usage": {
        Accounts: [
          account("needs-key", {
            Pools: [],
            Status: "reconnect_needed",
            IdleDays: 4,
            Details: details({
              FeeUSD: "10",
              ListValueUSD,
              UnpricedRequests: 3,
              Windows: [plan("weekly", 29, after(30))],
            }),
          }),
        ],
      },
    });

    await screen.findByRole("button", { name: "Reconnect needs-key" });
    const reconnecting = within(row("needs-key"));
    reconnecting.getByText("Reconnect needed.", { selector: "p" });
    reconnecting.getByText(usage);
    reconnecting.getByText("3 requests without a list price");
    expect(reconnecting.queryByRole("meter")).toBeNull();
    expect(reconnecting.queryByText("Idle for 4 days")).toBeNull();
  },
);

test.each([
  ["0", ""],
  ["10", "2.0× at list price (partial) · "],
])(
  "Used vs. paid totals unpriced requests across periods with a $%s fee",
  async (fee, ratioCaption) => {
    openAccounts({
      "account.usage": {
        Accounts: [
          account("free-cycle", {
            Pools: [],
            Details: details({
              FeeUSD: "0",
              RenewsAt: "2099-01-04T12:00:00Z",
              ListValueUSD: "7",
              UnpricedRequests: 1,
            }),
          }),
          account("rolling-period", {
            Pools: [],
            Details: details({
              FeeUSD: fee,
              ListValueUSD: "13",
              UnpricedRequests: 2,
            }),
          }),
        ],
      },
    });

    await screen.findByText("$7 (partial) used of $0 paid");
    const summary = within(
      screen.getByText("Used vs. paid").closest("article")!,
    );
    summary.getByText(`$20 (partial) / $${fee}`);
    summary.getByText(
      `${ratioCaption}Includes current billing cycles and the last 30 days · 3 requests without a list price`,
    );
  },
);

test("the page shows what is left in each account", async () => {
  const waiting = four[2] as { Until: string; Details: Values };
  waiting.Until = after(30);
  openAccounts({
    "account.usage": { Accounts: four, Pools: [pool] },
    "pool.list": [
      {
        ...pool,
        Members: ["go-1", "go-2", "glm-1", "kimi-1"].map((Key) => ({ Key })),
        Accounts: [],
      },
    ],
  });
  await screen.findByText("OpenCode Go · renews Jan 4");
  expect(card("Available accounts")).toBe(
    "Available accounts2 of 41 waits for a reset · 1 needs to reconnect",
  );
  expect(card("Next reset")).toBe("Next reset30mgo-2 · provider limit");
  expect(card("Used vs. paid")).toBe(
    "Used vs. paid$74 / $203.7× at list price this cycle · 2 without a known fee or value",
  );

  const list = screen.getByRole("list", { name: "Accounts of coding-pool" });
  expect(
    within(list)
      .getAllByRole("heading")
      .map((item) => item.textContent),
  ).toEqual(["go-1", "go-2", "glm-1", "kimi-1"]);
  screen.getByText("Reset soonest first");
  screen.getByText("Owner only");

  expect(row("go-1").textContent).toMatch(
    /5-hour38% left · resets 3h 40mWeekly71% left · resets \w+MonthlyUsage unknown · resets Jan \dActive\$61.50 used of \$10 paid$/,
  );
  const bars = within(row("go-1")).getAllByRole("meter");
  expect(bars.map((bar) => bar.getAttribute("aria-label"))).toEqual([
    "5-hour window of go-1",
    "Weekly window of go-1",
  ]);
  expect(bars[0].getAttribute("aria-valuetext")).toBe("62% used, 38% left");

  within(row("go-2")).getByText("Waiting for reset");
  within(row("go-2")).getByText("Next try: 30m.");
  within(row("go-2")).getByText("0% left · resets 1h 12m");
  within(row("glm-1")).getByText("Estimated");
  within(row("glm-1")).getByText("~90% left · resets 4h 30m");
  within(row("glm-1")).getByText("Idle for 9 days");
  within(row("kimi-1")).getByText("Reconnect needed");
  within(row("kimi-1")).getByText(
    "Reconnect needed. Requests use the other accounts.",
  );
  expect(within(row("kimi-1")).queryByRole("meter")).toBeNull();
});

test("the next reset advances when its deadline passes", async () => {
  const now = Date.parse("2026-12-30T00:00:00Z");
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  const { calls } = prepareAccounts({
    "account.usage": {
      Accounts: [
        account("Soon", {
          Pools: [],
          Details: details({
            Windows: [plan("daily", 20, new Date(now + 3300).toISOString())],
          }),
        }),
        account("Later", {
          Pools: [],
          Details: details({
            Windows: [
              plan("daily", 30, new Date(now + 4 * minute).toISOString()),
            ],
          }),
        }),
      ],
      Pools: [],
    },
  });
  await act(async () => {
    render(
      <LanguageProvider initial={{ lang: "en", messages: source }}>
        <Console />
      </LanguageProvider>,
    );
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });

  expect(card("Next reset")).toBe("Next reset1mSoon · Daily window");
  act(() => rs.advanceTimersByTime(3300));
  expect(card("Next reset")).toBe("Next reset4mLater · Daily window");
  expect(within(row("Soon")).getByText("Stale")).toBeTruthy();
  expect(within(row("Soon")).getByText("80% left · resets now")).toBeTruthy();
  expect(within(row("Later")).getByText("70% left · resets 4m")).toBeTruthy();

  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "de" },
  });
  await act(async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
  });
  expect(card("Nächste Zurücksetzung")).toBe(
    "Nächste Zurücksetzung4 Min.Later · Zeitfenster: Täglich",
  );
  expect(within(row("Soon")).getByText("Veraltet")).toBeTruthy();
  expect(
    within(row("Soon")).getByText("80 % übrig · Zurücksetzung: jetzt"),
  ).toBeTruthy();
  expect(
    within(row("Later")).getByText("70 % übrig · Zurücksetzung: 4 Min."),
  ).toBeTruthy();
  expect(sent(calls, "account.usage")).toHaveLength(1);
});

test.each([
  [null, "40msecond · Weekly window"],
  [100, "40msecond · Weekly window"],
  [0, "20mfirst · Daily window"],
])(
  "Next reset picks the earliest window with confirmed allowance when the earlier window reports %s percent used",
  async (earlierUsed, expected) => {
    openAccounts({
      "account.usage": {
        Accounts: [
          account("first", {
            Pools: [],
            Details: details({
              Windows: [plan("daily", earlierUsed, after(20))],
            }),
          }),
          account("second", {
            Pools: [],
            Details: details({
              Windows: [plan("weekly", 90, after(40))],
            }),
          }),
        ],
        Pools: [],
      },
    });

    await screen.findByRole("heading", { name: "first" });
    expect(card("Next reset")).toBe(`Next reset${expected}`);
  },
);

test("used vs. paid shows a known zero subscription fee without a ratio", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [
        account("free-plan", {
          Pools: [],
          Details: details({ FeeUSD: "0", ListValueUSD: "7" }),
        }),
      ],
      Pools: [],
    },
  });

  await screen.findByText("$7 used of $0 paid");
  expect(card("Used vs. paid")).toBe("Used vs. paid$7 / $0");
});

test.each([
  ["10", "$20", "1.5× at list price · "],
  ["0", "$0", ""],
])(
  "used vs. paid names both periods with a fee of %s",
  async (FeeUSD, paid, ratio) => {
    openAccounts({
      "account.usage": {
        Accounts: [
          account("rolling", {
            Pools: [],
            Details: details({ FeeUSD, ListValueUSD: "20" }),
          }),
          account("renewing", {
            Pools: [],
            Details: details({
              FeeUSD,
              ListValueUSD: "10",
              RenewsAt: "2099-01-04T12:00:00Z",
            }),
          }),
        ],
        Pools: [],
      },
    });

    await screen.findByText(`$20 used of $${FeeUSD} paid`);
    expect(card("Used vs. paid")).toBe(
      `Used vs. paid$30 / ${paid}${ratio}Includes current billing cycles and the last 30 days`,
    );
  },
);

test.each([
  [null, " in the last 30 days"],
  [
    "2099-01-04T12:00:00Z",
    " · Includes current billing cycles and the last 30 days",
  ],
])(
  "used vs. paid includes a free plan with renewal %s alongside paid plans",
  async (RenewsAt, period) => {
    openAccounts({
      "account.usage": {
        Accounts: [
          account("free-plan", {
            Pools: [],
            Details: details({ FeeUSD: "0.00", ListValueUSD: "7", RenewsAt }),
          }),
          account("paid-plan", {
            Pools: [],
            Details: details({ FeeUSD: "10", ListValueUSD: "13" }),
          }),
          account("unknown-fee", {
            Pools: [],
            Details: details({ ListValueUSD: "9" }),
          }),
        ],
        Pools: [],
      },
    });

    await screen.findByText("$13 used of $10 paid");
    expect(card("Used vs. paid")).toBe(
      `Used vs. paid$20 / $102.0× at list price${period} · 1 without a known fee or value`,
    );
  },
);

test("an account explains why it needs its person", async () => {
  const broken = (Key: string, more: Values = {}) =>
    account(Key, { Status: "reconnect_needed", ...more });
  openAccounts({
    "account.usage": {
      Accounts: [
        broken("expired", {
          Details: details({ ExpiresAt: "2026-01-01T00:00:00Z" }),
        }),
        broken("recovered"),
        broken("alone", { Pools: [] }),
        account("spent", {
          Pools: [],
          Status: "exhausted",
          Until: after(30),
        }),
        account("fresh", { Pools: [], Status: "unknown", IdleDays: 3 }),
      ],
      Pools: [pool, { ...pool, Name: "empty" }],
    },
    "pool.list": [
      {
        ...pool,
        Members: [],
        Accounts: [{ Key: "recovered", Reason: "account_owner_unavailable" }],
      },
    ],
  });
  await screen.findByText(
    /^Confirm again that this is your account, or ask for access to this workspace\. No other account in this pool/,
  );
  within(row("expired")).getByText(/^This key expired\. No other account/);
  within(
    screen.getByRole("list", { name: "Accounts without a pool" }),
  ).getByText("Reconnect needed.", { selector: "p" });
  within(row("spent")).getByText("Exhausted");
  within(row("spent")).getByText(
    "The plan has no allowance left. Next try: 30m.",
  );
  within(row("fresh")).getByText("Unknown");
  within(row("fresh")).getByText("Not used yet");
  screen.getByText(
    "This pool has no accounts, so its routes serve no requests.",
  );
});

test("a delayed pool list keeps reconnect guidance neutral until the reason arrives", async () => {
  let answer!: (response: Response) => void;
  const promise = new Promise<Response>((resolve) => {
    answer = resolve;
  });
  openAccounts({
    "account.usage": {
      Accounts: [account("recovered", { Status: "reconnect_needed" })],
      Pools: [pool],
    },
    "pool.list": promise,
  });

  const heading = await screen.findByRole("heading", { name: "recovered" });
  const reconnecting = within(heading.closest("li")!);
  reconnecting.getByText(/^Reconnect needed\./, { selector: "p" });
  expect(
    reconnecting.queryByText(/^The provider rejected this key\./),
  ).toBeNull();

  answer(
    Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify([
        {
          ...pool,
          Members: [{ Key: "recovered" }],
          Accounts: [{ Key: "recovered", Reason: "account_owner_unavailable" }],
        },
      ]),
    }),
  );
  await reconnecting.findByText(/^Confirm again that this is your account/);
});

test("a failed pool list keeps reconnect guidance neutral and shows the request ID", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [account("needs-key", { Status: "reconnect_needed" })],
      Pools: [pool],
    },
    "pool.list": Response.json(
      { code: "unavailable", requestId: "test-reply" },
      { status: 503 },
    ),
  });

  await screen.findByText(
    "Some details could not be loaded. Refresh to try again. Could not verify the result. Check your connection and the current state before retrying. Request ID test-reply",
  );
  const reconnecting = within(row("needs-key"));
  reconnecting.getByText(/^Reconnect needed\./, { selector: "p" });
  expect(
    reconnecting.queryByText(/^The provider rejected this key\./),
  ).toBeNull();
});

test("a partial-load warning keeps the request ID of each failed supplementary read", async () => {
  openAccounts({
    "account.usage": { Accounts: [account("go-1")], Pools: [pool] },
    "provider.list": Response.json(
      { code: "unavailable", requestId: "provider-reply" },
      { status: 503 },
    ),
    "catalog.search": Response.json(
      { code: "unavailable", requestId: "catalog-reply" },
      { status: 503 },
    ),
    "pool.list": Response.json(
      { code: "unavailable", requestId: "pool-reply" },
      { status: 503 },
    ),
  });

  const warning = await screen.findByText(/^Some details could not be loaded/);
  expect(warning.textContent).toBe(
    "Some details could not be loaded. Refresh to try again. Could not verify the result. Check your connection and the current state before retrying. Request ID provider-reply · Could not verify the result. Check your connection and the current state before retrying. Request ID catalog-reply · Could not verify the result. Check your connection and the current state before retrying. Request ID pool-reply",
  );
  expect(row("go-1")).toBeTruthy();
});

test("a listed-order pool applies the pool.list order while the catalog loads", async () => {
  let releaseCatalog!: (value: unknown) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const heldCatalog = new Promise<unknown>((resolve) => {
    releaseCatalog = resolve;
  });
  const orderedPool = { ...pool, Strategy: "ordered" };
  openAccounts({
    "account.usage": {
      Accounts: [account("red"), account("blue")],
      Pools: [orderedPool],
    },
    "pool.list": [
      {
        ...orderedPool,
        Members: [{ Key: "blue" }, { Key: "red" }],
        Accounts: [],
      },
    ],
    "catalog.search": heldCatalog as unknown as Values,
  });
  await screen.findByText("Listed order");
  const names = () =>
    within(screen.getByRole("list", { name: "Accounts of coding-pool" }))
      .getAllByRole("heading")
      .map((item) => item.textContent);
  await waitFor(() => expect(names()).toEqual(["blue", "red"]));
  within(row("blue")).getByText("opencode-go");
  releaseCatalog(presets);
  await within(row("blue")).findByText("OpenCode Go");
  expect(names()).toEqual(["blue", "red"]);
});

test("a listed-order pool does not claim an order before pool.list answers", async () => {
  let releasePool!: (value: unknown) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const heldPool = new Promise<unknown>((resolve) => {
    releasePool = resolve;
  });
  openAccounts({
    "account.usage": {
      Accounts: [account("red"), account("blue")],
      Pools: [{ ...pool, Strategy: "ordered" }],
    },
    "pool.list": heldPool as unknown as Values,
  });
  await screen.findByRole("heading", { name: "red" });
  expect(screen.queryByText("Listed order")).toBeNull();
  releasePool([
    {
      ...pool,
      Strategy: "ordered",
      Members: [{ Key: "blue" }, { Key: "red" }],
      Accounts: [],
    },
  ]);
  await screen.findByText("Listed order");
  const names = () =>
    within(screen.getByRole("list", { name: "Accounts of coding-pool" }))
      .getAllByRole("heading")
      .map((item) => item.textContent);
  await waitFor(() => expect(names()).toEqual(["blue", "red"]));
});

test("an unauthorized reason explains that the provider rejected the key", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [account("unauthorized", { Status: "reconnect_needed" })],
      Pools: [pool],
    },
    "pool.list": [
      {
        ...pool,
        Members: [{ Key: "unauthorized" }],
        Accounts: [{ Key: "unauthorized", Reason: "unauthorized" }],
      },
    ],
  });

  await screen.findByRole("button", { name: "Reconnect unauthorized" });
  await within(row("unauthorized")).findByText(
    /^The provider rejected this key\./,
  );
});

test("an unrecognized reason keeps reconnect guidance neutral", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [account("unknown-reason", { Status: "reconnect_needed" })],
      Pools: [pool],
    },
    "pool.list": [
      {
        ...pool,
        Members: [{ Key: "unknown-reason" }],
        Accounts: [{ Key: "unknown-reason", Reason: "unexpected_reason" }],
      },
    ],
  });

  await screen.findByRole("button", { name: "Reconnect unknown-reason" });
  const reconnecting = within(row("unknown-reason"));
  reconnecting.getByText(/^Reconnect needed\./, { selector: "p" });
  expect(
    reconnecting.queryByText(/^The provider rejected this key\./),
  ).toBeNull();
});

test("a manager sees only the status of another person's account", async () => {
  openAccounts({
    "account.usage": {
      Accounts: [
        account("bob-1", {
          Owner: "bob",
          Status: "reconnect_needed",
          IdleDays: 4,
          Details: null,
        }),
      ],
      Pools: [{ ...pool, Owner: "bob" }],
    },
  });
  await screen.findByText("OpenCode Go · bob@example.org");
  within(row("bob-1")).getByText("Reconnect needed");
  within(row("bob-1")).getByText("Only the owner can see the plan and usage.");
  expect(row("bob-1").textContent).not.toMatch(/used|Idle|list price/);
  expect(screen.queryByRole("button", { name: /Reconnect|Edit pool/ })).toBe(
    null,
  );
  expect(card("Available accounts")).toBe(
    "Available accounts0 of 0You have no connected accounts",
  );
});

test("the first use and missing permissions have their own text", async () => {
  const none = { "account.usage": { Accounts: [], Pools: [] } };
  openAccounts(none);
  await screen.findByRole("heading", { name: "No accounts yet" });
  expect(button("+ Connect account")).toBeTruthy();
  cleanup();

  openAccounts(none, ["view"]);
  await screen.findByText(/^You need permission to manage keys/);
  expect(screen.queryByRole("button", { name: "+ Connect account" })).toBe(
    null,
  );
});

test("denied and failed requests stay visible", async () => {
  openAccounts({
    "account.usage": Response.json(
      { code: "permission_denied" },
      { status: 403 },
    ),
  });
  expect((await screen.findByRole("alert")).textContent).toMatch(
    /^Access denied\./,
  );
  cleanup();

  const failed = Response.json(
    { code: "unavailable", requestId: "test-reply" },
    { status: 503 },
  );
  const { results } = openAccounts({
    "account.usage": { Accounts: four, Pools: [pool] },
    "catalog.search": failed,
  });
  await screen.findByText(
    "Some details could not be loaded. Refresh to try again. Could not verify the result. Check your connection and the current state before retrying. Request ID test-reply",
  );
  // A failed refresh keeps the known accounts.
  results["account.usage"] = failed;
  fireEvent.click(button("Refresh"));
  await screen.findByText(
    "Could not verify the result. Check your connection and the current state before retrying. Request ID test-reply",
  );
  expect(row("go-1")).toBeTruthy();
  screen.getByText("Stale data. Refresh to check for changes.");
});

test("connecting an account sends the key once and clears its input", async () => {
  const { calls, results } = openAccounts({
    "account.usage": { Accounts: [account("go-1")], Pools: [pool] },
    "account.connect": Response.json(
      {
        code: "invalid_argument",
        details: [
          { debug: { message: "This value is not valid.", field: "/Pool" } },
        ],
      },
      { status: 400 },
    ),
  });
  await screen.findByRole("heading", { name: "go-1" });
  fireEvent.click(button("+ Connect account"));
  const service = await screen.findByLabelText("Service");
  expect(document.activeElement).toBe(service);
  await screen.findByRole("option", { name: "Kimi Code" });
  expect(
    within(service)
      .getAllByRole("option")
      .map((item) => item.textContent),
  ).toEqual(["Choose your subscription", "Kimi Code", "OpenCode Go"]);
  enter("Service", "opencode-go");
  expect(
    screen
      .getByRole("link", { name: /^Create a key at OpenCode Go/ })
      .getAttribute("href"),
  ).toBe("https://opencode.ai/console");
  expect(
    screen
      .getByRole("link", { name: /^Read the terms of OpenCode Go/ })
      .getAttribute("href"),
  ).toBe("https://opencode.ai/terms");

  const secret = screen.getByLabelText("Key") as HTMLInputElement;
  const consent = screen.getByLabelText(
    "This is my own account, and the provider's terms allow this use",
  ) as HTMLInputElement;
  expect(secret.type).toBe("password");
  expect(consent.required).toBe(true);
  expect((screen.getByLabelText("Pool") as HTMLInputElement).value).toBe(
    "coding-pool",
  );
  enter("Account name", "go-1");
  enter("Key", "private-key");
  const form = secret.closest("form")!;
  fireEvent.submit(form);
  screen.getByText(
    "An account with this name already exists. Choose a new name, or close this form and use “Reconnect” to replace its key.",
  );
  expect(sent(calls, "account.connect")).toEqual([]);

  enter("Account name", "go-2");
  enter("Plan (optional)", "Go");
  enter("Next renewal (optional)", "2027-01-11");
  fireEvent.click(consent);
  fireEvent.submit(form);
  await screen.findByText("This value is not valid. (/Pool)");
  expect(secret.value).toBe("");
  expect(sent(calls, "account.connect")).toEqual([
    {
      Service: "opencode-go",
      Name: "go-2",
      Pool: "coding-pool",
      Secret: "private-key",
      OwnAccount: true,
      Plan: {
        Name: "Go",
        CycleStart: "2027-01-11T00:00:00Z",
      },
    },
  ]);

  results["account.connect"] = { Replaced: false };
  enter("Key", "private-key");
  fireEvent.submit(form);
  await screen.findByText(/^Request ID/);
  expect(document.body.innerHTML).not.toContain("private-key");
  expect(JSON.stringify({ ...sessionStorage })).not.toContain("private-key");
  await waitFor(() => expect(sent(calls, "account.usage")).toHaveLength(2));
});

test("connecting an account rechecks names when a refresh adds an existing account", async () => {
  let releaseAccounts!: (value: unknown) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const heldAccounts = new Promise<unknown>((resolve) => {
    releaseAccounts = resolve;
  });
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: [account("red"), account("blue")],
      Pools: [pool],
    },
    "account.connect": { Replaced: false },
  });
  await screen.findByRole("heading", { name: "red" });
  results["account.usage"] = heldAccounts as unknown as Values;
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(sent(calls, "account.usage")).toHaveLength(2));

  fireEvent.click(button("+ Connect account"));
  await screen.findByRole("option", { name: "OpenCode Go" });
  enter("Service", "opencode-go");
  enter("Account name", "third");
  enter("Key", "inert-placeholder");
  fireEvent.click(
    screen.getByLabelText(
      "This is my own account, and the provider's terms allow this use",
    ),
  );

  releaseAccounts({
    Accounts: [account("third"), account("red"), account("blue")],
    Pools: [pool],
  });
  await screen.findByRole("heading", { name: "third" });
  fireEvent.submit(screen.getByLabelText("Key").closest("form")!);
  expect(
    within(screen.getByRole("dialog")).getByRole("alert").textContent,
  ).toBe(
    "An account with this name already exists. Choose a new name, or close this form and use “Reconnect” to replace its key.",
  );
  expect(sent(calls, "account.connect")).toEqual([]);
});

test("connecting an account rejects names over 512 UTF-8 bytes", async () => {
  const { calls, results } = openAccounts({
    "account.usage": { Accounts: [], Pools: [pool] },
    "account.connect": Response.json(
      {
        code: "invalid_argument",
        details: [
          {
            debug: {
              message: "This value is not valid.",
              field: "/Name",
            },
          },
        ],
      },
      { status: 400 },
    ),
  });
  await screen.findByRole("heading", { name: "coding-pool" });
  fireEvent.click(button("+ Connect account"));
  await screen.findByRole("option", { name: "OpenCode Go" });
  enter("Service", "opencode-go");
  const name = screen.getByLabelText<HTMLInputElement>("Account name");
  const poolInput = screen.getByLabelText<HTMLInputElement>("Pool");
  const hint =
    "At most 512 bytes in UTF-8. Characters such as accented letters or emoji use more than one byte.";
  const hints = screen.getAllByText(hint);
  expect(hints).toHaveLength(2);
  expect(name.getAttribute("aria-describedby")).toBe(hints[0].id);
  expect(poolInput.getAttribute("aria-describedby")).toBe(hints[1].id);

  // Hangul syllables use three UTF-8 bytes, so 171 are 513 bytes.
  const korean = "가".repeat(171);
  expect(new TextEncoder().encode(korean)).toHaveLength(513);
  enter("Account name", korean);
  enter("Pool", "coding-pool");
  enter("Key", "private-key");
  fireEvent.click(screen.getByRole("checkbox"));
  const form = poolInput.closest("form")!;
  fireEvent.submit(form);
  expect(screen.getByRole("alert").textContent).toBe(
    "Account name is too long. Use at most 512 bytes in UTF-8. Characters such as accented letters or emoji use more than one byte.",
  );
  expect(name.value).toBe(korean);
  expect(sent(calls, "account.connect")).toEqual([]);

  const longPool = "a".repeat(513);
  enter("Account name", "go-1");
  enter("Pool", longPool);
  fireEvent.submit(form);
  expect(screen.getByRole("alert").textContent).toBe(
    "Pool is too long. Use at most 512 bytes in UTF-8. Characters such as accented letters or emoji use more than one byte.",
  );
  expect(poolInput.value).toBe(longPool);
  expect(sent(calls, "account.connect")).toEqual([]);

  // A value exactly at the limit is accepted.
  results["account.connect"] = { Replaced: false };
  enter("Pool", "a".repeat(512));
  fireEvent.submit(form);
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "opencode-go",
        Name: "go-1",
        Pool: "a".repeat(512),
        Secret: "private-key",
        OwnAccount: true,
      },
    ]),
  );
});

test("Connect account limits the renewal date to years 2000 through 2200", async () => {
  const { calls } = openAccounts({
    "account.usage": { Accounts: [], Pools: [] },
    "account.connect": { Replaced: false },
  });
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(button("+ Connect account"));
  await screen.findByRole("option", { name: "OpenCode Go" });
  enter("Service", "opencode-go");
  enter("Account name", "renewal-1");
  enter("Pool", "coding-pool");
  enter("Key", "renewal-key");
  fireEvent.click(screen.getByText("Optional plan, fee & renewal date"));
  const renewalLabel = "Next renewal (optional)";
  const renewal = screen.getByLabelText<HTMLInputElement>(renewalLabel);
  expect(renewal.min).toBe("2000-01-01");
  expect(renewal.max).toBe("2200-12-31");
  fireEvent.click(
    screen.getByLabelText(
      "This is my own account, and the provider's terms allow this use",
    ),
  );

  for (const invalid of ["1999-12-31", "2201-01-01"]) {
    enter(renewalLabel, invalid);
    expect(renewal.value).toBe(invalid);
    fireEvent.click(button("Connect account"));
    expect(screen.getByRole("alert").textContent).toBe(
      "Check Next renewal (optional).",
    );
    expect(sent(calls, "account.connect")).toEqual([]);
  }

  enter(renewalLabel, "2032-04-05");
  fireEvent.click(button("Connect account"));
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "opencode-go",
        Name: "renewal-1",
        Pool: "coding-pool",
        Secret: "renewal-key",
        OwnAccount: true,
        Plan: { CycleStart: "2032-04-05T00:00:00Z" },
      },
    ]),
  );
});

test("changing the subscription clears billing fields and requires a new acknowledgment", async () => {
  const { calls } = openAccounts({
    "account.usage": { Accounts: [], Pools: [] },
    "account.connect": { Replaced: false },
  });
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(button("+ Connect account"));
  await screen.findByRole("option", { name: "OpenCode Go" });
  enter("Service", "opencode-go");
  enter("Account name", "subscription-1");
  enter("Pool", "coding-pool");
  enter("Key", "subscription-key");
  fireEvent.click(screen.getByText("Optional plan, fee & renewal date"));
  enter("Plan (optional)", "Go");
  const feeLabel = "Fee per cycle in USD (optional)";
  const renewalLabel = "Next renewal (optional)";
  enter(feeLabel, "28.35");
  enter(renewalLabel, "2027-03-09");

  const acknowledgment = () =>
    screen.getByRole("checkbox", {
      name: "This is my own account, and the provider's terms allow this use",
    }) as HTMLInputElement;
  fireEvent.click(acknowledgment());
  expect(acknowledgment().checked).toBe(true);

  enter("Service", "kimi-code");
  screen.getByRole("link", { name: /^Read the terms of Kimi Code/ });
  expect(screen.queryByLabelText("Plan (optional)")).toBeNull();
  expect((screen.getByLabelText(feeLabel) as HTMLInputElement).value).toBe("");
  expect((screen.getByLabelText(renewalLabel) as HTMLInputElement).value).toBe(
    "",
  );
  expect(acknowledgment().checked).toBe(false);
  expect(acknowledgment().validity.valueMissing).toBe(true);
  fireEvent.click(button("Connect account"));
  expect(sent(calls, "account.connect")).toEqual([]);

  fireEvent.click(acknowledgment());
  fireEvent.click(button("Connect account"));
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "kimi-code",
        Name: "subscription-1",
        Pool: "coding-pool",
        Secret: "subscription-key",
        OwnAccount: true,
      },
    ]),
  );
});

test("the dialog reports a failed service list and tries again", async () => {
  const { results } = openAccounts({
    "account.usage": { Accounts: [], Pools: [] },
    "catalog.search": Response.json({ code: "unavailable" }, { status: 503 }),
  });
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(button("+ Connect account"));
  const retry = await screen.findByRole("button", { name: "Retry" });
  results["catalog.search"] = presets;
  fireEvent.click(retry);
  await screen.findByRole("option", { name: "OpenCode Go" });
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
});

test("an empty service catalog explains that no supported service is available", async () => {
  const { calls, results } = openAccounts({
    "account.usage": { Accounts: [], Pools: [] },
    "catalog.search": [],
  });
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(button("+ Connect account"));
  const service = (await screen.findByLabelText(
    "Service",
  )) as HTMLSelectElement;
  const alert = await screen.findByRole("alert");
  within(alert).getByText("No supported service is available to connect.");
  expect(service.disabled).toBe(true);
  expect(
    within(service)
      .getAllByRole("option")
      .map((item) => item.textContent),
  ).toEqual(["No supported services available"]);
  const submit = button("Connect account") as HTMLButtonElement;
  expect(submit.disabled).toBe(true);
  expect(screen.queryByText("Choose your subscription")).toBeNull();
  expect(sent(calls, "account.connect")).toEqual([]);

  results["catalog.search"] = presets;
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await screen.findByRole("option", { name: "OpenCode Go" });
  expect(document.activeElement).toBe(service);
  expect(service.disabled).toBe(false);
  expect(submit.disabled).toBe(false);
  expect(
    within(service)
      .getAllByRole("option")
      .map((item) => item.textContent),
  ).toEqual(["Choose your subscription", "Kimi Code", "OpenCode Go"]);
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a successful service retry returns focus to the Service selector", async () => {
  const { results } = openAccounts({
    "account.usage": { Accounts: [], Pools: [] },
    "catalog.search": Response.json({ code: "unavailable" }, { status: 503 }),
  });
  await screen.findByRole("heading", { name: "No accounts yet" });
  fireEvent.click(button("+ Connect account"));
  const retry = await screen.findByRole("button", { name: "Retry" });
  retry.focus();
  results["catalog.search"] = [presets[0]];
  fireEvent.click(retry);
  const service = await screen.findByLabelText("Service");
  await screen.findByRole("option", { name: "OpenCode Go" });
  expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  expect(document.activeElement).toBe(service);
  pressTab();
  expect(document.activeElement).toBe(screen.getByLabelText("Account name"));
});

test("Reconnect asks only for the new key", async () => {
  const { calls } = openAccounts({
    "account.usage": { Accounts: four, Pools: [pool] },
    "account.connect": { Replaced: true },
  });
  fireEvent.click(await screen.findByRole("button", { name: /^Reconnect/ }));
  screen.getByRole("heading", { name: "Reconnect kimi-1" });
  const secret = screen.getByLabelText("Key");
  expect(document.activeElement).toBe(secret);
  expect(screen.queryByLabelText("Service")).toBeNull();
  enter("Key", "new-key");
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.submit(secret.closest("form")!);
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "kimi-code",
        Name: "kimi-1",
        Pool: "coding-pool",
        Secret: "new-key",
        OwnAccount: true,
      },
    ]),
  );
});

test("Reconnect rejects a pool name over 512 UTF-8 bytes", async () => {
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: [
        account("red", {
          Providers: ["kimi-code"],
          Pools: [],
          Status: "reconnect_needed",
        }),
      ],
      Pools: [pool],
    },
    "account.connect": Response.json(
      {
        code: "invalid_argument",
        details: [
          {
            debug: {
              message: "This value is not valid.",
              field: "/Pool",
            },
          },
        ],
      },
      { status: 400 },
    ),
  });
  fireEvent.click(await screen.findByRole("button", { name: /^Reconnect/ }));
  screen.getByRole("heading", { name: "Reconnect red" });
  const poolInput = screen.getByLabelText<HTMLInputElement>("Pool");
  expect(
    screen.getByText(
      "At most 512 bytes in UTF-8. Characters such as accented letters or emoji use more than one byte.",
    ),
  ).toBeTruthy();
  enter("Pool", "a".repeat(513));
  enter("Key", "new-key");
  fireEvent.click(screen.getByRole("checkbox"));
  const form = poolInput.closest("form")!;
  fireEvent.submit(form);
  expect(screen.getByRole("alert").textContent).toBe(
    "Pool is too long. Use at most 512 bytes in UTF-8. Characters such as accented letters or emoji use more than one byte.",
  );
  expect(poolInput.value).toBe("a".repeat(513));
  expect(sent(calls, "account.connect")).toEqual([]);

  results["account.connect"] = { Replaced: true };
  enter("Pool", "coding-pool");
  fireEvent.submit(form);
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "kimi-code",
        Name: "red",
        Pool: "coding-pool",
        Secret: "new-key",
        OwnAccount: true,
      },
    ]),
  );
});

test("Reconnect recognizes a service base URL with a /v1 suffix", async () => {
  const { calls } = openAccounts({
    "provider.list": [
      { Name: "kimi-code", BaseURL: "https://api.kimi.ai/coding/v1/" },
    ],
    "account.usage": {
      Accounts: [
        account("kimi-1", {
          Providers: ["kimi-code"],
          Status: "reconnect_needed",
        }),
      ],
      Pools: [pool],
    },
    "account.connect": { Replaced: true },
  });
  fireEvent.click(await screen.findByRole("button", { name: /^Reconnect/ }));
  screen.getByRole("heading", { name: "Reconnect kimi-1" });
  expect(
    screen.queryByRole("heading", { name: "Save provider key" }),
  ).toBeNull();
  expect(screen.queryByLabelText("Provider name")).toBeNull();
  enter("Key", "new-key");
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.submit(screen.getByLabelText("Key").closest("form")!);
  await waitFor(() =>
    expect(sent(calls, "account.connect")).toEqual([
      {
        Service: "kimi-code",
        Name: "kimi-1",
        Pool: "coding-pool",
        Secret: "new-key",
        OwnAccount: true,
      },
    ]),
  );
});

test("Reconnect keeps a subscription flow when the catalog fails and recovers", async () => {
  const { results } = openAccounts({
    "provider.list": [
      { Name: "kimi-code", BaseURL: "https://api.kimi.ai/coding" },
    ],
    "catalog.search": presets,
    "account.usage": {
      Accounts: [
        account("red", {
          Providers: ["kimi-code"],
          Pools: [],
          Status: "reconnect_needed",
        }),
      ],
      Pools: [],
    },
  });
  const reconnect = () => button("Reconnect red");
  fireEvent.click(await screen.findByRole("button", { name: "Reconnect red" }));
  screen.getByRole("heading", { name: "Reconnect red" });
  fireEvent.click(button("Cancel"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  results["catalog.search"] = Response.json(
    { code: "unavailable", requestId: "catalog-reply" },
    { status: 503 },
  );
  fireEvent.click(button("Refresh"));
  await screen.findByText(/Request ID catalog-reply/);
  fireEvent.click(reconnect());
  screen.getByRole("heading", { name: "Reconnect red" });
  expect(
    screen.queryByRole("heading", { name: "Save provider key" }),
  ).toBeNull();
  fireEvent.click(button("Cancel"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  results["catalog.search"] = presets;
  fireEvent.click(button("Refresh"));
  await waitFor(() =>
    expect(screen.queryByText(/Request ID catalog-reply/)).toBeNull(),
  );
  fireEvent.click(reconnect());
  screen.getByRole("heading", { name: "Reconnect red" });
  expect(
    screen.queryByRole("heading", { name: "Save provider key" }),
  ).toBeNull();
});

test("Reconnect asks for a catalog retry before choosing a form", async () => {
  const { results } = openAccounts({
    "provider.list": [
      { Name: "kimi-code", BaseURL: "https://api.kimi.ai/coding" },
    ],
    "catalog.search": Response.json(
      { code: "unavailable", requestId: "catalog-reply" },
      { status: 503 },
    ),
    "account.usage": {
      Accounts: [
        account("red", {
          Providers: ["kimi-code"],
          Pools: [],
          Status: "reconnect_needed",
        }),
      ],
      Pools: [],
    },
  });
  fireEvent.click(await screen.findByRole("button", { name: "Reconnect red" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(
    screen.queryByRole("heading", { name: "Save provider key" }),
  ).toBeNull();
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Some details could not be loaded. Refresh to try again.",
  );

  results["catalog.search"] = presets;
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  fireEvent.click(button("Reconnect red"));
  screen.getByRole("heading", { name: "Reconnect red" });
  expect(
    screen.queryByRole("heading", { name: "Save provider key" }),
  ).toBeNull();
});

test("an account of an uncurated provider reconnects with a provider key", async () => {
  const { calls } = openAccounts({
    "credential.set": {},
    "account.usage": {
      Accounts: [
        account("own-1", {
          Providers: ["custom"],
          Pools: [],
          Status: "reconnect_needed",
        }),
      ],
      Pools: [],
    },
  });
  fireEvent.click(await screen.findByRole("button", { name: /^Reconnect/ }));
  screen.getByRole("heading", { name: "Save provider key" });
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByText(/^Optional account, quota group/));
  expect(dialog.queryByLabelText(/^Upstream account/)).toBeNull();
  const provider = dialog.getByLabelText<HTMLInputElement>("Provider name");
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  expect(provider.value).toBe("custom");
  expect(name.value).toBe("own-1");
  expect(provider.readOnly).toBe(true);
  expect(name.readOnly).toBe(true);
  // The gateway rejects a new key after a password recovery without it.
  const own = screen.getByLabelText(/^This is my own account/);
  expect((own as HTMLInputElement).required).toBe(true);
  fireEvent.click(own);
  enter("New secret", "new-key");
  fireEvent.submit(button("Save provider key").closest("form")!);
  await waitFor(() =>
    expect(sent(calls, "credential.set")).toEqual([
      {
        Provider: "custom",
        Name: "own-1",
        Secret: "new-key",
        OwnAccount: true,
      },
    ]),
  );
});

/** Holds the answer to the next `pool.list` of Edit pool. */
async function startEdit(name = "coding-pool") {
  await screen.findByRole("button", { name: `Edit pool ${name}` });
  const fetched = rs.mocked(globalThis.fetch);
  const answer = fetched.getMockImplementation()!;
  let release = () => {};
  let released: Promise<Response> | undefined;
  fetched.mockImplementation((input, options) => {
    if (released || JSON.parse(String(options?.body)).action !== "pool.list")
      return answer(input, options);
    // Build the reply now so a later change to the mocked result does not
    // alter the delayed answer of the earlier read.
    const response = answer(input, { ...options, signal: null });
    return (released = new Promise((resolve) => {
      // The answer arrives also after the page aborted the request.
      release = () => resolve(response);
    }));
  });
  fireEvent.click(button(`Edit pool ${name}`));
  await waitFor(() => expect(released).toBeDefined());
  return async () => {
    release();
    await released;
    await new Promise((resolve) => setTimeout(resolve));
  };
}

const stored = {
  ...pool,
  Members: [{ Key: "go-1" }],
  Accounts: [],
};

function trackScroll() {
  const descriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "scrollIntoView",
  );
  const scrolled: {
    target: HTMLElement;
    options?: ScrollIntoViewOptions;
  }[] = [];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: function (this: HTMLElement, options?: ScrollIntoViewOptions) {
      scrolled.push({ target: this, options });
    },
  });
  return {
    scrolled,
    restore() {
      if (descriptor) {
        Object.defineProperty(
          HTMLElement.prototype,
          "scrollIntoView",
          descriptor,
        );
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
      }
    },
  };
}

test("a late pool does not open after a workspace change", async () => {
  openAccounts({
    "identity.list": {
      Actor: "me",
      Workspaces: [
        { ID: "w", Name: "Workspace one" },
        { ID: "w2", Name: "Workspace two" },
      ],
      Permissions: {
        w: ["view", "manage_keys"],
        w2: ["view", "manage_keys"],
      },
    },
    "account.usage": { Accounts: [account("go-1")], Pools: [pool] },
    "pool.list": [stored],
  });
  const finish = await startEdit();
  fireEvent.change(screen.getByRole("combobox", { name: "Workspace" }), {
    target: { value: "w2" },
  });
  await screen.findByRole("button", { name: "Edit pool coding-pool" });
  await finish();
  expect(screen.queryByRole("button", { name: "Save pool" })).toBeNull();
  // The new workspace can still open its own pool.
  fireEvent.click(button("Edit pool coding-pool"));
  await screen.findByRole("button", { name: "Save pool" });
});

test("a late pool does not replace another form", async () => {
  openAccounts({
    "account.usage": { Accounts: [account("go-1")], Pools: [pool] },
    "pool.list": [stored],
  });
  const finish = await startEdit();
  fireEvent.click(button("+ Connect account"));
  enter("Key", "typed");
  await finish();
  expect((screen.getByLabelText("Key") as HTMLInputElement).value).toBe(
    "typed",
  );
  expect(screen.queryByRole("button", { name: "Save pool" })).toBeNull();
});

test("Edit pool returns focus to the selected button after closing the editor", async () => {
  const pools = [
    pool,
    { Name: "backup-pool", Owner: "me", Strategy: "reset_soonest" },
    { Name: "final-pool", Owner: "me", Strategy: "reset_soonest" },
  ];
  const { calls } = openAccounts({
    "account.usage": {
      Accounts: [account("go-1", { Pools: ["final-pool"] })],
      Pools: pools,
    },
    "pool.list": pools.map((item) => ({
      ...item,
      Members: [{ Key: "go-1" }],
      Accounts: [],
    })),
  });
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));
  const trigger = (await screen.findByRole("button", {
    name: "Edit pool final-pool",
  })) as HTMLButtonElement;

  // The initiating button stays focused and marked busy while pool.list runs.
  trigger.focus();
  const finish = await startEdit("final-pool");
  expect(trigger.disabled).toBe(false);
  expect(trigger.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(trigger);
  await finish();
  await screen.findByRole("button", { name: "Save pool" });
  expect(screen.getByLabelText("Order of the accounts")).toBe(
    document.activeElement,
  );

  fireEvent.click(button("Cancel"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(document.activeElement).toBe(trigger);

  trigger.focus();
  fireEvent.click(trigger);
  await screen.findByRole("button", { name: "Save pool" });
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  // Native Escape cancels a modal dialog and closes it when not prevented.
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
    true,
  );
  act(() => dialog.close());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(document.activeElement).toBe(trigger);
});

test("Edit pool starts from the current pool and keeps its models", async () => {
  const Models = { m: ["m", "vendor/m"] };
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: [
        account("go-1"),
        account("go-2"),
        account("new", { Pools: [] }),
      ],
      Pools: [pool],
    },
    "pool.set": {},
  });
  await screen.findByRole("heading", { name: "coding-pool" });
  results["pool.list"] = [
    {
      ...pool,
      Models,
      Members: [{ Key: "go-2", Tier: 1 }, { Key: "go-1" }],
      Accounts: [],
    },
  ];
  fireEvent.click(button("Edit pool coding-pool"));
  await screen.findByRole("button", { name: "Save pool" });
  enter("Order of the accounts", "ordered");
  fireEvent.click(screen.getByRole("checkbox", { name: "go-1" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "new" }));
  enter("Tier of new", "2");
  fireEvent.submit(button("Save pool").closest("form")!);
  await waitFor(() =>
    expect(sent(calls, "pool.set")).toEqual([
      {
        Name: "coding-pool",
        Strategy: "ordered",
        Members: [
          { Key: "go-2", Tier: 1 },
          { Key: "new", Tier: 2 },
        ],
        Models,
      },
    ]),
  );
});

test("a late Edit pool read does not overwrite settings loaded by a refresh", async () => {
  const orderedPool = { ...pool, Strategy: "ordered" };
  const oldPool = {
    ...orderedPool,
    Members: [{ Key: "red" }, { Key: "blue" }],
    Accounts: [],
    Models: { model: ["old"] },
  };
  const newPool = {
    ...orderedPool,
    Members: [{ Key: "blue" }, { Key: "red" }],
    Accounts: [],
    Models: { model: ["new"] },
  };
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: [account("red"), account("blue")],
      Pools: [orderedPool],
    },
    "pool.list": [oldPool],
    "pool.set": {},
  });
  await screen.findByText("Listed order");
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));
  const names = () =>
    within(screen.getByRole("list", { name: "Accounts of coding-pool" }))
      .getAllByRole("heading")
      .map((item) => item.textContent);
  expect(names()).toEqual(["red", "blue"]);

  const finish = await startEdit();
  results["pool.list"] = [newPool];
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(names()).toEqual(["blue", "red"]));

  await finish();
  await screen.findByRole("button", { name: "Save pool" });
  fireEvent.click(button("Save pool"));
  await waitFor(() =>
    expect(sent(calls, "pool.set")).toEqual([
      {
        Name: "coding-pool",
        Strategy: "ordered",
        Members: [
          { Key: "blue", Tier: 0 },
          { Key: "red", Tier: 0 },
        ],
        Models: { model: ["new"] },
      },
    ]),
  );
});

test("an Edit pool read stays newer than an earlier pending page read", async () => {
  const orderedPool = { ...pool, Strategy: "ordered" };
  const pagePool = {
    ...orderedPool,
    Members: [{ Key: "red" }, { Key: "blue" }],
    Accounts: [],
    Models: { model: ["old"] },
  };
  const editPool = {
    ...orderedPool,
    Members: [{ Key: "blue" }, { Key: "red" }],
    Accounts: [],
    Models: { model: ["new"] },
  };
  let resolvePage!: (value: unknown) => void;
  let resolveEdit!: (value: unknown) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const pageRead = new Promise<unknown>((resolve) => {
    resolvePage = resolve;
  });
  const editRead = new Promise<unknown>((resolve) => {
    resolveEdit = resolve;
  });
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: [account("red"), account("blue")],
      Pools: [orderedPool],
    },
    "pool.list": pageRead as unknown as Values,
    "pool.set": {},
  });
  const editButton = await screen.findByRole("button", {
    name: "Edit pool coding-pool",
  });
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));
  results["pool.list"] = editRead as unknown as Values;
  fireEvent.click(editButton);
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(2));

  resolvePage([pagePool]);
  await screen.findByText("Listed order");
  resolveEdit([editPool]);
  await screen.findByRole("button", { name: "Save pool" });
  fireEvent.click(button("Save pool"));
  await waitFor(() =>
    expect(sent(calls, "pool.set")).toEqual([
      {
        Name: "coding-pool",
        Strategy: "ordered",
        Members: [
          { Key: "blue", Tier: 0 },
          { Key: "red", Tier: 0 },
        ],
        Models: { model: ["new"] },
      },
    ]),
  );
});

test("Edit pool saves the reordered members of a listed-order pool", async () => {
  const orderedPool = { ...pool, Strategy: "ordered" };
  const { calls } = openAccounts({
    "account.usage": {
      Accounts: [account("go-1"), account("go-2"), account("go-3")],
      Pools: [orderedPool],
    },
    "pool.list": [
      {
        ...orderedPool,
        Members: ["go-1", "go-3", "go-2"].map((Key) => ({ Key, Tier: 2 })),
      },
    ],
    "pool.set": {},
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit pool coding-pool" }),
  );
  await screen.findByRole("button", { name: "Save pool" });
  fireEvent.click(screen.getByRole("checkbox", { name: "go-3" }));

  fireEvent.click(button("Move down go-1"));
  expect(screen.getByRole("checkbox", { name: "go-1" })).toBe(
    document.activeElement,
  );
  fireEvent.click(button("Move down go-2"));
  fireEvent.click(button("Move up go-2"));
  expect(sent(calls, "pool.set")).toEqual([]);

  enter("Order of the accounts", "balanced");
  expect(screen.queryByRole("button", { name: "Move up go-2" })).toBeNull();
  enter("Order of the accounts", "ordered");
  expect((button("Move up go-2") as HTMLButtonElement).disabled).toBe(true);
  fireEvent.click(button("Save pool"));
  await waitFor(() =>
    expect(sent(calls, "pool.set")).toEqual([
      {
        Name: "coding-pool",
        Strategy: "ordered",
        Members: [
          { Key: "go-2", Tier: 2 },
          { Key: "go-1", Tier: 2 },
        ],
      },
    ]),
  );
});

test("Edit pool rejects a fractional tier that would become zero", async () => {
  const orderedPool = { ...pool, Strategy: "ordered" };
  const { calls } = openAccounts({
    "account.usage": {
      Accounts: [account("north"), account("south")],
      Pools: [orderedPool],
    },
    "pool.list": [
      {
        ...orderedPool,
        Members: [
          { Key: "north", Tier: 2 },
          { Key: "south", Tier: 1 },
        ],
        Accounts: [],
      },
    ],
    "pool.set": {},
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit pool coding-pool" }),
  );
  await screen.findByRole("button", { name: "Save pool" });
  expect(screen.getByLabelText<HTMLInputElement>("Tier of north").value).toBe(
    "2",
  );
  expect(screen.getByLabelText<HTMLInputElement>("Tier of south").value).toBe(
    "1",
  );

  // 1e-400 passes native number validation but converts to zero.
  enter("Tier of north", "1e-400");
  expect(screen.getByLabelText<HTMLInputElement>("Tier of north").value).toBe(
    "1e-400",
  );
  fireEvent.submit(button("Save pool").closest("form")!);
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter a whole number from 0 to 100 for Tier of north.",
  );
  expect(sent(calls, "pool.set")).toEqual([]);

  // The control is also rejected without sending the pool.
  enter("Tier of north", "100.1");
  expect(
    screen.getByLabelText<HTMLInputElement>("Tier of north").validity.valid,
  ).toBe(false);
  fireEvent.click(button("Save pool"));
  expect(screen.getByRole("alert").textContent).toBe(
    "Enter a whole number from 0 to 100 for Tier of north.",
  );
  expect(sent(calls, "pool.set")).toEqual([]);
});

test("Edit pool prevents selecting more than 64 accounts", async () => {
  const accounts = Array.from({ length: 65 }, (_, i) =>
    account(`account-${i}`),
  );
  const Members = accounts.slice(0, 64).map(({ Key }) => ({ Key }));
  openAccounts({
    "account.usage": { Accounts: accounts, Pools: [pool] },
    "pool.list": [{ ...pool, Members, Accounts: [] }],
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit pool coding-pool" }),
  );
  await screen.findByRole("button", { name: "Save pool" });

  const sixtyFifth = screen.getByLabelText("account-64") as HTMLInputElement;
  expect(sixtyFifth.disabled).toBe(true);
  expect(screen.getByText("A pool can have at most 64 accounts.")).toBeTruthy();
  fireEvent.click(screen.getByLabelText("account-0"));
  expect(sixtyFifth.disabled).toBe(false);
});

test("Delete pool asks for a confirmation", async () => {
  const { calls } = openAccounts({
    "account.usage": { Accounts: [], Pools: [pool] },
    "pool.list": [{ ...pool, Members: null, Accounts: [] }],
    "pool.delete": true,
  });
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit pool coding-pool" }),
  );
  fireEvent.click(await screen.findByRole("button", { name: "Delete pool" }));
  expect(sent(calls, "pool.delete")).toEqual([]);
  fireEvent.click(
    screen.getByLabelText("Remove this pool and keep its accounts"),
  );
  fireEvent.submit(button("Delete pool").closest("form")!);
  await waitFor(() =>
    expect(sent(calls, "pool.delete")).toEqual([{ Name: "coding-pool" }]),
  );
});

test("a pool that disappeared is not recreated", async () => {
  openAccounts({ "account.usage": { Accounts: [], Pools: [pool] } });
  fireEvent.click(
    await screen.findByRole("button", { name: "Edit pool coding-pool" }),
  );
  await screen.findByText("This pool no longer exists. Refresh the page.");
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("a failed pool read during Edit pool reveals the alert from the final pool", async () => {
  const pools = Array.from({ length: 24 }, (_, index) => ({
    ...pool,
    Name: `pool-${index + 1}`,
  }));
  const { calls, results } = openAccounts({
    "account.usage": {
      Accounts: pools.map(({ Name }) =>
        account(`account-${Name}`, { Pools: [Name] }),
      ),
      Pools: pools,
    },
    "pool.list": pools.map(({ Name }) => ({
      ...pool,
      Name,
      Members: [{ Key: `account-${Name}` }],
      Accounts: [],
    })),
  });
  const last = await screen.findByRole("button", {
    name: `Edit pool ${pools[23].Name}`,
  });
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));
  expect(screen.queryByRole("alert")).toBeNull();

  const tracking = trackScroll();
  try {
    results["pool.list"] = Response.json(
      { code: "unavailable" },
      { status: 503 },
    );
    // A browser activates the focused button with Enter by firing click.
    last.focus();
    expect(document.activeElement).toBe(last);
    fireEvent.click(last);

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe(
      "Could not verify the result. Check your connection and the current state before retrying.",
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(alert);
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
  } finally {
    tracking.restore();
  }
});

test("Refresh clears a missing-pool notice when the pool returns", async () => {
  const { calls, results } = openAccounts({
    "account.usage": { Accounts: [account("go-1")], Pools: [pool] },
    "pool.list": [stored],
  });
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));

  results["pool.list"] = [];
  fireEvent.click(button("Edit pool coding-pool"));
  await screen.findByText("This pool no longer exists. Refresh the page.");
  expect(screen.queryByRole("dialog")).toBeNull();

  results["account.usage"] = {
    Accounts: [account("go-1")],
    Pools: [pool],
  };
  results["pool.list"] = [stored];
  fireEvent.click(button("Refresh"));
  await waitFor(() =>
    expect(
      screen.queryByText("This pool no longer exists. Refresh the page."),
    ).toBeNull(),
  );
  expect(sent(calls, "pool.list")).toHaveLength(3);
});

test("Refresh keeps a missing-pool notice while the pool stays absent", async () => {
  const ordered = { ...pool, Strategy: "ordered" };
  const { calls, results } = openAccounts({
    "account.usage": { Accounts: [account("go-1")], Pools: [ordered] },
    "pool.list": [stored],
  });
  await screen.findByText("Listed order");
  await waitFor(() => expect(sent(calls, "pool.list")).toHaveLength(1));

  results["pool.list"] = [];
  fireEvent.click(button("Edit pool coding-pool"));
  await screen.findByText("This pool no longer exists. Refresh the page.");

  results["account.usage"] = {
    Accounts: [account("go-1")],
    Pools: [ordered],
  };
  results["pool.list"] = [];
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(screen.queryByText("Listed order")).toBeNull());
  screen.getByText("This pool no longer exists. Refresh the page.");
  expect(sent(calls, "pool.list")).toHaveLength(3);
});

test("times, amounts and percentages keep small and large values distinct", () => {
  const now = new Date("2026-12-25T12:00:00").getTime();
  const at = (minutes: number) =>
    new Date(now + minutes * minute).toISOString();
  expect([-1, 1, 59, 60, 1439].map((n) => formatWait(at(n), now))).toEqual([
    "now",
    "1m",
    "59m",
    "1h 0m",
    "23h 59m",
  ]);
  expect(formatWait(at(3 * 1440), now)).toBe("Mon");
  expect(formatWait(at(7 * 1440), now)).toBe("Jan 1");
  expect([0, 0.001, 10, 13.99, 1234.5].map(formatMoney)).toEqual([
    "$0",
    "<$0.01",
    "$10",
    "$13.99",
    "$1,234.50",
  ]);
  expect([0, 62, 99.9, 100, 120].map(percentLeft)).toEqual([100, 38, 1, 0, 0]);
});

test("a renewal shows the calendar day of the gateway in every time zone", () => {
  const zone = process.env.TZ;
  try {
    for (const name of ["Pacific/Auckland", "Pacific/Honolulu", "UTC"]) {
      process.env.TZ = name;
      expect(formatRenewal("2027-01-11T00:00:00Z")).toBe("Jan 11");
      expect(formatRenewal("2027-01-11T12:00:00Z")).toBe("Jan 11");
    }
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});
