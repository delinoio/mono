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
import { Console } from "./console";
import { source } from "./i18n";
import { LanguageProvider } from "./language";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

const review = {
  Provider: "opencode-go",
  Model: "step-5",
  Current: { InputUSD: "0.000001", OutputUSD: "0.0000027" },
  Proposed: { InputUSD: "0", OutputUSD: "0" },
  Source: "models.dev",
  At: new Date(Date.now() - 2 * 3_600_000).toISOString(),
  Proposal: "p1",
  Kept: false,
};

const otherReview = { ...review, Model: "other-model", Proposal: "p2" };

function openModels(responses: Values, permissions = ["view", "manage"]) {
  const calls: { action: string; input: Values }[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: permissions },
    },
    "model.list": [{ Provider: "opencode-go", ID: "step-5" }],
    "model.review": [],
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, input: JSON.parse(inputJson) });
    const result = await results[action];
    if (result instanceof Response) return result.clone();
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(
    <LanguageProvider initial={{ lang: "en", messages: source }}>
      <Console />
    </LanguageProvider>,
  );
  return { calls, results };
}

function failure(code: string, status: number) {
  return Response.json({ code }, { status });
}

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

function missingReview() {
  return Response.json(
    {
      code: "invalid_argument",
      details: [
        {
          debug: {
            code: "invalid_input",
            field: "/ID",
            message: "This model has no price change to decide.",
          },
        },
      ],
    },
    { status: 400 },
  );
}

test("without a pending review, the Models page has no review section", async () => {
  const { calls } = openModels({});
  await screen.findByRole("region", { name: "Models table" });
  await waitFor(() =>
    expect(calls.map((call) => call.action)).toContain("model.review"),
  );
  expect(screen.queryByText("Price changes to review")).toBeNull();
});

test("a person compares and accepts a price change", async () => {
  const { calls, results } = openModels({ "model.review": [review] });
  await screen.findByRole("heading", { name: "Price changes to review" });
  screen.getByText(
    "These are large changes or drops to zero. The current price stays until you accept.",
  );
  expect(screen.getByText("models.dev · updated 2h ago").textContent).toBe(
    "models.dev · updated 2h ago",
  );
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  within(table).getByText("$1.00 / $2.70");
  within(table).getByText("$0.00 / $0.00");

  results["model.review"] = [];
  fireEvent.click(
    screen.getByRole("button", {
      name: "Accept new price of step-5 from opencode-go",
    }),
  );
  await screen.findByText(
    "The new price for step-5 from opencode-go is now in use.",
  );
  expect(calls.find((call) => call.action === "model.resolve")?.input).toEqual({
    Provider: "opencode-go",
    ID: "step-5",
    Proposal: "p1",
    Decision: "accept",
  });
  expect(screen.queryByText("Price changes to review")).toBeNull();
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.list")).toHaveLength(
      2,
    ),
  );
});

test("price confirmations use the selected language after refreshing and comparing models", async () => {
  const alpha = { ...review, Provider: "alpha", Model: "sample" };
  const beta = { ...alpha, Provider: "beta", Proposal: "p2" };
  const models = [
    { Provider: "alpha", ID: "sample" },
    { Provider: "beta", ID: "sample" },
  ];
  const { calls, results } = openModels({
    "model.list": models,
    "model.review": [alpha, beta],
    "model.compare": failure("internal", 500),
  });
  const acceptAlpha = await screen.findByRole("button", {
    name: "Accept new price of sample from alpha",
  });
  results["model.review"] = [beta];
  await act(async () => {
    fireEvent.click(acceptAlpha);
  });
  const english = "The new price for sample from alpha is now in use.";
  screen.getByText(english);

  fireEvent.change(screen.getByRole("combobox", { name: "Language" }), {
    target: { value: "ko" },
  });
  const refresh = await screen.findByRole("button", { name: "새로고침" });
  const beforeRefresh = calls.length;
  await act(async () => {
    fireEvent.click(refresh);
  });
  expect(calls.slice(beforeRefresh).map((call) => call.action)).toEqual([
    "identity.list",
    "model.list",
    "model.review",
  ]);
  expect(screen.queryByText(english)).toBeNull();
  const translated = "alpha의 sample에 새 가격을 적용했습니다.";
  screen.getByText(translated);

  for (const { Provider } of models) {
    fireEvent.click(
      screen.getByRole("checkbox", {
        name: `비교할 ${Provider}의 sample 선택`,
      }),
    );
  }
  fireEvent.click(screen.getByRole("button", { name: "선택 항목 비교(2)" }));
  await screen.findByText(
    "요청에 실패했습니다. 다시 시도하기 전에 요청 상태를 확인해 주세요.",
  );
  expect(calls.find((call) => call.action === "model.compare")?.input).toEqual({
    Models: models,
  });
  screen.getByText(translated);

  results["model.review"] = [];
  fireEvent.click(
    screen.getByRole("button", { name: "beta의 sample 새 가격 수락" }),
  );
  await screen.findByText("beta의 sample에 새 가격을 적용했습니다.");
  expect(screen.queryByText(translated)).toBeNull();
});

test("mixed price proposals identify the source in each row", async () => {
  const providerReview = {
    ...review,
    Source: "provider",
  };
  const modelsDevReview = otherReview;
  openModels({ "model.review": [providerReview, modelsDevReview] });

  await screen.findByRole("heading", { name: "Price changes to review" });
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  const providerRow = within(table).getByText("step-5");
  const modelsDevRow = within(table).getByText("other-model");

  expect(providerRow.closest("tr")?.textContent).toContain("Provider");
  expect(providerRow.closest("tr")?.textContent).not.toContain("models.dev");
  expect(modelsDevRow.closest("tr")?.textContent).toContain("models.dev");
  expect(modelsDevRow.closest("tr")?.textContent).not.toContain("Provider");
});

test("Keep current identifies the provider when two reviews share a model ID", async () => {
  const alpha = { ...review, Provider: "alpha" };
  const beta = { ...review, Provider: "beta", Proposal: "p2" };
  const { calls, results } = openModels({
    "model.list": [
      { Provider: alpha.Provider, ID: alpha.Model },
      { Provider: beta.Provider, ID: beta.Model },
    ],
    "model.review": [alpha, beta],
  });
  const keep = await screen.findByRole("button", {
    name: "Keep current price of step-5 from beta",
  });
  results["model.review"] = [alpha];
  fireEvent.click(keep);
  await screen.findByText("step-5 from beta keeps its current price.");
  expect(calls.find((call) => call.action === "model.resolve")?.input).toEqual({
    Provider: "beta",
    ID: "step-5",
    Proposal: "p2",
    Decision: "keep",
  });
  expect(
    screen.queryByRole("button", {
      name: "Keep current price of step-5 from beta",
    }),
  ).toBeNull();
  screen.getByRole("button", {
    name: "Keep current price of step-5 from alpha",
  });
});

test("an outdated proposal is replaced and asks again", async () => {
  const { results } = openModels({
    "model.review": [review],
    "model.resolve": failure("already_exists", 409),
  });
  const accept = await screen.findByRole("button", { name: /^Accept/ });
  results["model.review"] = [
    {
      ...review,
      Proposal: "p2",
      Proposed: { InputUSD: "0.00002", OutputUSD: "0.00004" },
    },
  ];
  fireEvent.click(accept);
  await screen.findByText("$20.00 / $40.00");
  expect(screen.getByRole("alert").textContent).toBe(
    "This price changed again. Review the new proposal before you decide.",
  );
});

test("a proposal accepted elsewhere is removed after reloading reviews", async () => {
  const { calls, results } = openModels({
    "model.review": [review, otherReview],
    "model.resolve": missingReview(),
  });
  const accept = await screen.findByRole("button", {
    name: "Accept new price of step-5 from opencode-go",
  });
  results["model.review"] = [otherReview];
  fireEvent.click(accept);

  await waitFor(() => {
    expect(accept.isConnected).toBe(false);
    expect(
      screen.getByRole("button", {
        name: "Accept new price of other-model from opencode-go",
      }),
    ).toHaveProperty("disabled", false);
  });
  expect(calls.filter((call) => call.action === "model.review")).toHaveLength(
    2,
  );
  expect(screen.queryByRole("alert")).toBeNull();
  expect(
    screen.queryByRole("button", { name: /current price of step-5/ }),
  ).toBeNull();
});

test("a resolved proposal stays out of the list when reloading fails", async () => {
  const { results } = openModels({
    "model.review": [review, otherReview],
    "model.resolve": missingReview(),
  });
  const accept = await screen.findByRole("button", {
    name: "Accept new price of step-5 from opencode-go",
  });
  results["model.review"] = failure("unavailable", 503);
  fireEvent.click(accept);

  await screen.findByText(/^Could not check for price changes\./);
  expect(
    screen.queryByText(/^This model has no price change to decide\./),
  ).toBeNull();
  expect(screen.queryAllByRole("button", { name: /price of step-5/ })).toEqual(
    [],
  );
  expect(
    screen.getByRole("button", { name: /^Accept.*other-model/ }),
  ).toHaveProperty("disabled", false);
});

test("an accepted proposal is removed when a refresh replaces its row", async () => {
  const sample = { ...review, Provider: "alpha", Model: "sample" };
  const { calls, results } = openModels({
    "model.list": [{ Provider: "alpha", ID: "sample" }],
    "model.review": [sample],
  });
  const accept = await screen.findByRole("button", {
    name: "Accept new price of sample from alpha",
  });
  let finishDecision!: () => void;
  results["model.resolve"] = new Promise<null>((resolve) => {
    finishDecision = () => resolve(null);
  });
  fireEvent.click(accept);

  results["model.review"] = [{ ...sample }];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.list")).toHaveLength(
      2,
    ),
  );
  await act(async () => {});

  results["model.review"] = failure("unavailable", 503);
  finishDecision();
  await screen.findByText("The new price for sample from alpha is now in use.");
  await screen.findByText(/^Could not check for price changes\./);
  expect(screen.queryAllByRole("button", { name: /price of sample/ })).toEqual(
    [],
  );
  expect(screen.queryByText("Price changes to review")).toBeNull();
});

test("a failed decision error clears when a refresh removes its proposal", async () => {
  const alpha = { ...review, Provider: "alpha", Model: "sample" };
  const beta = {
    ...review,
    Provider: "beta",
    Model: "other-model",
    Proposal: "p2",
  };
  const { calls, results } = openModels({
    "model.list": [
      { Provider: alpha.Provider, ID: alpha.Model },
      { Provider: beta.Provider, ID: beta.Model },
    ],
    "model.review": [alpha, beta],
    "model.resolve": Response.json(
      { code: "unavailable", requestId: "req-8473" },
      { status: 503 },
    ),
  });
  const acceptAlpha = await screen.findByRole("button", {
    name: "Accept new price of sample from alpha",
  });
  fireEvent.click(acceptAlpha);
  await screen.findByText(/Request ID req-8473$/);

  results["model.review"] = [beta];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.review").length).toBe(
      2,
    ),
  );
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(
    screen.getByRole("button", {
      name: "Accept new price of other-model from beta",
    }),
  ).toHaveProperty("disabled", false);
});

test("a failed price decision reveals its error with the affected row", async () => {
  const proposals = Array.from({ length: 20 }, (_, index) => ({
    ...review,
    Model: `model-${index + 1}`,
    Proposal: `p${index + 1}`,
  }));
  const models = proposals.map(({ Provider, Model }) => ({
    Provider,
    ID: Model,
  }));
  let finishDecision!: (response: Response) => void;
  const { calls } = openModels({
    "model.list": models,
    "model.review": proposals,
    "model.resolve": new Promise<Response>((resolve) => {
      finishDecision = resolve;
    }),
  });
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  const accept = await screen.findByRole("button", {
    name: "Accept new price of model-20 from opencode-go",
  });
  await waitFor(() => expect(accept).toHaveProperty("disabled", false));
  const row = accept.closest("tr");
  const tracking = trackScroll();
  try {
    accept.focus();
    fireEvent.click(accept);
    expect(
      calls.filter((call) => call.action === "model.resolve"),
    ).toHaveLength(1);
    expect(screen.queryByRole("alert")).toBeNull();

    finishDecision(
      Response.json(
        { code: "internal", requestId: "req-9686" },
        { status: 500 },
      ),
    );
    const alert = await screen.findByRole("alert");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(table.contains(alert)).toBe(true);
    expect(alert.textContent).toBe(
      "Request failed. Check its status before retrying. Request ID req-9686",
    );
    expect(alert.closest("tr")).toBe(row);
    expect(document.activeElement).toBe(accept);
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
    expect(accept).toHaveProperty("disabled", false);
    expect(
      screen.getByRole("button", {
        name: "Keep current price of model-20 from opencode-go",
      }),
    ).toHaveProperty("disabled", false);
  } finally {
    tracking.restore();
  }
});

test("other proposals cannot be decided while reviews reload", async () => {
  const { calls, results } = openModels({
    "model.review": [review, otherReview],
    "model.resolve": missingReview(),
  });
  const accept = await screen.findByRole("button", {
    name: "Accept new price of step-5 from opencode-go",
  });
  let finishReload!: (reviews: (typeof review)[]) => void;
  results["model.review"] = new Promise<(typeof review)[]>((resolve) => {
    finishReload = resolve;
  });
  fireEvent.click(accept);

  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.review")).toHaveLength(
      2,
    ),
  );
  const keepOther = screen.getByRole("button", { name: /^Keep.*other-model/ });
  const acceptOther = screen.getByRole("button", {
    name: /^Accept.*other-model/,
  });
  expect(keepOther).toHaveProperty("disabled", true);
  expect(acceptOther).toHaveProperty("disabled", true);
  fireEvent.click(keepOther);
  expect(calls.filter((call) => call.action === "model.resolve")).toHaveLength(
    1,
  );

  finishReload([otherReview]);
  await waitFor(() => expect(keepOther).toHaveProperty("disabled", false));
  results["model.resolve"] = null;
  results["model.review"] = [];
  fireEvent.click(keepOther);
  await screen.findByText(
    "other-model from opencode-go keeps its current price.",
  );
  expect(
    screen.queryByRole("button", { name: /^Accept.*other-model/ }),
  ).toBeNull();
});

test.each([
  ["tab", "tab", "Sync status", /^Catalog/],
  ["page", "button", "Providers", "Models"],
] as const)(
  "a pending Keep survives a change of %s",
  async (_, role, away, back) => {
    let finishKeep!: (result: null) => void;
    const { calls, results } = openModels({
      "model.review": [review],
      "model.resolve": new Promise<null>((resolve) => {
        finishKeep = resolve;
      }),
    });
    fireEvent.click(await screen.findByRole("button", { name: /^Keep/ }));

    let finishStaleReview!: (reviews: (typeof review)[]) => void;
    results["model.review"] = new Promise<(typeof review)[]>((resolve) => {
      finishStaleReview = resolve;
    });
    fireEvent.click(screen.getByRole(role, { name: away }));
    expect(screen.queryByRole("region", { name: "Models table" })).toBeNull();
    fireEvent.click(await screen.findByRole(role, { name: back }));
    await screen.findByRole("region", { name: "Models table" });
    const readsWhilePending = calls.filter(
      (call) => call.action === "model.review",
    ).length;

    results["model.list"] = failure("unavailable", 503);
    results["model.review"] = [];
    await act(async () => finishKeep(null));
    await screen.findByText(/^Could not verify the result\./);
    await act(async () => finishStaleReview([review]));

    expect(
      screen.queryByRole("button", { name: /^Accept.*step-5/ }),
    ).toBeNull();
    expect(readsWhilePending).toBe(1);
    expect(calls.filter((call) => call.action === "model.review")).toHaveLength(
      2,
    );
  },
);

test("changes of further rates are visible", async () => {
  openModels({
    "model.review": [
      {
        ...review,
        Current: {
          ...review.Current,
          CachedUSD: "0.0000001",
          CacheWriteUSD: "0.000002",
        },
        Proposed: {
          ...review.Current,
          CachedUSD: "0.000001",
          CacheWriteUSD: "0.000002",
          Tiers: [
            { AboveInput: 200000, InputUSD: "0.00001", OutputUSD: "0.00002" },
          ],
        },
      },
    ],
  });
  await screen.findByText("Cached: $0.10");
  screen.getByText("Cached: $1.00");
  screen.getByText("Above 200,000 tokens: —");
  screen.getByText("Above 200,000 tokens: $10.00 / $20.00");
  expect(screen.queryByText(/Cache write/)).toBeNull();
});

test.each([
  ["0.00000000004", "0", "Cached: $0.00004", "Cached: $0.00"],
  ["0.000000000005", "4e-11", "Cached: $0.000005", "Cached: $0.00004"],
  [undefined, "0e-99", "Cached: —", "Cached: $0.00"],
  [
    "0.000000400000000000000001",
    "0.000000400000000000000002",
    "Cached: $0.400000000000000001",
    "Cached: $0.400000000000000002",
  ],
])(
  "compares cache rates %s and %s exactly",
  async (before, after, oldText, newText) => {
    openModels({
      "model.review": [
        {
          ...review,
          Current: { ...review.Current, CachedUSD: before },
          Proposed: { ...review.Current, CachedUSD: after },
        },
      ],
    });
    const table = await screen.findByRole("region", {
      name: "Price changes table",
    });
    const [, current, proposed] = within(table).getAllByRole("cell");
    expect(current.textContent).toBe(`$1.00 / $2.70${oldText}`);
    expect(proposed.textContent).toBe(`$1.00 / $2.70${newText}`);
  },
);

test("equivalent decimal rates do not appear as changes", async () => {
  openModels({
    "model.review": [
      {
        ...review,
        Current: {
          ...review.Current,
          CachedUSD: "0.0000000000400",
          CacheWriteUSD: "0",
          Tiers: [
            { ...review.Current, AboveInput: 200000, CachedUSD: "5e-12" },
          ],
        },
        Proposed: {
          ...review.Current,
          CachedUSD: "004.00e-11",
          CacheWriteUSD: "0.000",
          Tiers: [
            {
              ...review.Current,
              AboveInput: 200000,
              CachedUSD: "0.0000000000050",
            },
          ],
        },
      },
    ],
  });
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  expect(within(table).queryByText(/^Cached|^Cache write|^Above/)).toBeNull();
});

test("a changed tier cache-write rate retains its precision", async () => {
  const tier = { ...review.Current, AboveInput: 200000 };
  openModels({
    "model.review": [
      {
        ...review,
        Current: {
          ...review.Current,
          Tiers: [{ ...tier, CacheWriteUSD: "4e-11" }],
        },
        Proposed: {
          ...review.Current,
          Tiers: [{ ...tier, CacheWriteUSD: "5e-12" }],
        },
      },
    ],
  });
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  within(table).getByText("Above 200,000 tokens · Cache write: $0.00004");
  within(table).getByText("Above 200,000 tokens · Cache write: $0.000005");
});

test("a viewer sees the change without the decision", async () => {
  openModels({ "model.review": [review] }, ["view"]);
  await screen.findByText("Price changes to review");
  expect(screen.queryByRole("button", { name: /^Accept|^Keep/ })).toBeNull();
});

test("a failed check is visible and keeps the model list", async () => {
  openModels({ "model.review": failure("unavailable", 503) });
  await screen.findByText(/^Could not check for price changes\./);
  screen.getByRole("region", { name: "Models table" });
});

test("a pending price check stays visible across an initial check and a retry", async () => {
  let finishInitial!: (reviews: (typeof review)[]) => void;
  const { calls, results } = openModels({
    "model.list": [{ Provider: "opencode-go", ID: "step-5" }],
    "model.review": new Promise<(typeof review)[]>((resolve) => {
      finishInitial = resolve;
    }),
  });
  await screen.findByRole("region", { name: "Models table" });
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.review")).toHaveLength(
      1,
    ),
  );
  const initial = await screen.findByText("Checking for price changes…");
  expect(initial.getAttribute("role")).toBe("status");
  expect(initial.hidden).toBe(false);
  expect(screen.queryByRole("alert")).toBeNull();

  await act(async () => finishInitial([review]));
  await screen.findByRole("heading", { name: "Price changes to review" });
  await waitFor(() =>
    expect(screen.queryByText("Checking for price changes…")).toBeNull(),
  );

  results["model.review"] = failure("unavailable", 503);
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(/^Could not check for price changes\./);
  expect(screen.queryByText("Checking for price changes…")).toBeNull();

  let finishRetry!: (reviews: (typeof review)[]) => void;
  results["model.review"] = new Promise<(typeof review)[]>((resolve) => {
    finishRetry = resolve;
  });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(calls.filter((call) => call.action === "model.review")).toHaveLength(
      3,
    ),
  );
  const retry = await screen.findByText("Checking for price changes…");
  expect(retry.getAttribute("role")).toBe("status");
  expect(retry.hidden).toBe(false);
  screen.getByText(/^Could not check for price changes\./);

  await act(async () => finishRetry([]));
  await waitFor(() =>
    expect(screen.queryByText("Checking for price changes…")).toBeNull(),
  );
  await waitFor(() =>
    expect(
      screen.queryByText(/^Could not check for price changes\./),
    ).toBeNull(),
  );
  expect(screen.queryByText("Price changes to review")).toBeNull();
  screen.getByRole("region", { name: "Models table" });
});

test("a pending decision names its proposal and action, keeps focus and locks the table", async () => {
  const models = Array.from({ length: 20 }, (_, index) => ({
    Provider: "opencode-go",
    ID: `model-${index}`,
  }));
  const reviews = models.map((model, index) => ({
    ...review,
    Model: model.ID,
    Proposal: `p${index}`,
  }));
  let finishDecision!: (result: Response) => void;
  const { calls } = openModels({
    "model.list": models,
    "model.review": reviews,
    "model.resolve": new Promise<Response>((resolve) => {
      finishDecision = resolve;
    }),
  });
  const table = await screen.findByRole("region", {
    name: "Price changes table",
  });
  const accept = within(table).getByRole<HTMLButtonElement>("button", {
    name: "Accept new price of model-19 from opencode-go",
  });
  accept.focus();
  expect(document.activeElement).toBe(accept);
  fireEvent.click(accept);
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "model.resolve"),
    ).toHaveLength(1),
  );

  const status = await screen.findByText(
    "Accepting the new price of model-19 from opencode-go…",
  );
  expect(status.getAttribute("role")).toBe("status");
  expect(status.hidden).toBe(false);
  expect(accept.textContent).toBe("Accepting…");
  expect(accept.getAttribute("aria-label")).toBe(
    "Accepting the new price of model-19 from opencode-go…",
  );
  expect(accept.disabled).toBe(false);
  expect(accept.getAttribute("aria-disabled")).toBe("true");
  expect(accept.getAttribute("aria-busy")).toBe("true");
  expect(document.activeElement).toBe(accept);
  expect(accept.closest("tr")?.getAttribute("aria-busy")).toBe("true");
  expect(table.getAttribute("aria-busy")).toBe("true");
  const buttons = within(table).getAllByRole<HTMLButtonElement>("button");
  expect(buttons).toHaveLength(40);
  expect(buttons.filter((button) => button.disabled)).toHaveLength(39);
  fireEvent.click(accept);
  expect(calls.filter((call) => call.action === "model.resolve")).toHaveLength(
    1,
  );

  await act(async () => {
    finishDecision(
      Response.json(
        { code: "internal", requestId: "req-9685" },
        { status: 500 },
      ),
    );
  });
  await screen.findByRole("alert");
  await waitFor(() =>
    expect(screen.queryByText(/^Accepting the new price/)).toBeNull(),
  );
  expect(accept.textContent).toBe("Accept");
  expect(accept.disabled).toBe(false);
  expect(document.activeElement).toBe(accept);
});
