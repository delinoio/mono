// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

type List = string[] | null;

/**
 * Signs in on Policies with `Effective` as the lists and `Limits` as the layer
 * limits of both scopes.
 */
async function openPolicies(
  Models: List,
  Providers: List,
  Limits: Values[] = [],
) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["manage_keys", "manage", "view"] },
    },
    "key.list": [{ ID: "key-a" }],
    "policy.get": { Effective: { Models, Providers }, Limits },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/policies");
  render(<Console />);
  await screen.findByText("Effective limits");
}

async function selectKey() {
  fireEvent.click(
    screen.getByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "key-a (key-a)" });
  fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
    target: { value: "key-a" },
  });
  await waitFor(() => expect(screen.queryByText("Loading policy…")).toBeNull());
}

function row(label: string) {
  return screen.getByText(label).nextElementSibling!.textContent;
}

test.each([
  {
    name: "empty models",
    Models: [],
    Providers: null,
    models: "Grants nothing",
    providers: "All configured providers",
  },
  {
    name: "empty providers",
    Models: null,
    Providers: [],
    models: "All workspace aliases",
    providers: "Grants nothing",
  },
  {
    name: "no restriction",
    Models: null,
    Providers: null,
    models: "All workspace aliases",
    providers: "All configured providers",
  },
  {
    name: "listed entries",
    Models: ["gpt-4o"],
    Providers: ["openai"],
    models: "gpt-4o",
    providers: "openai",
  },
])(
  "both scopes show $name of the effective lists",
  async ({ Models, Providers, models, providers }) => {
    await openPolicies(Models, Providers);
    expect(row("Allowed models")).toBe(models);
    expect(row("Allowed providers")).toBe(providers);

    await selectKey();
    expect(row("Allowed models")).toBe(models);
    expect(row("Allowed providers")).toBe(providers);
  },
);

test("long effective model IDs render in a policy card badge list", async () => {
  const model = `model-${"x".repeat(72)}`;
  await openPolicies([model], null);

  const badge = screen.getByText(model, { selector: ".badge" });
  expect(badge.closest(".policy-grid .pill-list")).not.toBeNull();
});

test.each([
  {
    name: "only a token cap",
    Limits: [{ Tokens: 4567 }],
    tokens: "4,567 tokens",
    requests: "Unlimited",
  },
  {
    name: "only a request cap",
    Limits: [{ Requests: 123 }],
    tokens: "Unlimited",
    requests: "123 requests",
  },
  {
    name: "both caps",
    Limits: [{ Tokens: 4567, Requests: 123 }],
    tokens: "4,567 tokens",
    requests: "123 requests",
  },
  {
    name: "the smallest cap of each layer",
    Limits: [{ Tokens: 4567 }, { Tokens: 9000, Requests: 1 }],
    tokens: "4,567 tokens",
    requests: "1 request",
  },
])(
  "both scopes show $name in the effective limits",
  async ({ Limits, tokens, requests }) => {
    await openPolicies(null, null, Limits);
    expect(row("Token cap")).toBe(tokens);
    expect(row("Request cap")).toBe(requests);

    await selectKey();
    expect(row("Token cap")).toBe(tokens);
    expect(row("Request cap")).toBe(requests);
  },
);

test("both scopes show a TPM limit independently of RPM", async () => {
  await openPolicies(null, null, [{ TPM: 150 }]);
  expect(row("Requests / min (RPM)")).toBe("Unlimited");
  expect(row("Tokens / min (TPM)")).toBe("150 tokens");

  await selectKey();
  expect(row("Requests / min (RPM)")).toBe("Unlimited");
  expect(row("Tokens / min (TPM)")).toBe("150 tokens");
});

const daily = { Period: "daily", Amount: 2_000_000, Action: "block" };

test.each([
  {
    name: "a lifetime budget",
    Limits: [{ Budget: 5_000_000 }],
    budget: "$5.00",
  },
  {
    name: "the largest safe lifetime budget",
    Limits: [{ Budget: 9_007_199_254_740_991 }],
    budget: "$9,007,199,254.740991",
  },
  {
    name: "a blocking daily budget without a lifetime budget",
    Limits: [{ Windows: [daily] }],
    budget: "$2.00 Daily",
  },
  {
    name: "a warning window that blocks nothing",
    Limits: [{ Windows: [{ ...daily, Action: "warn" }] }],
    budget: "Unlimited",
  },
  {
    name: "a lifetime budget and calendar windows of two layers",
    Limits: [
      { Budget: 9_000_000, Windows: [{ ...daily, Amount: 3_000_000 }] },
      {
        Windows: [
          { Period: "monthly", Amount: 40_000_000, Action: "block" },
          daily,
        ],
      },
    ],
    budget: "$9.00 · $2.00 Daily · $40.00 Monthly",
  },
])(
  "both scopes show $name in the effective budget",
  async ({ Limits, budget }) => {
    await openPolicies(null, null, Limits);
    expect(row("Budget")).toBe(budget);

    await selectKey();
    expect(row("Budget")).toBe(budget);
  },
);
