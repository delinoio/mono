// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const routes = [
  { Provider: "north", Model: "small", Key: "key-north", Cost: 1200 },
  { Provider: "south", Model: "large", Key: "key-south", Cost: 4800 },
];
const quotes = [
  { Expected: 1200, Maximum: 2400, Known: true },
  { Expected: 4800, Maximum: 9600, Known: true },
];
const prices = [
  { InputUSD: "0.000001", OutputUSD: "0.000002" },
  { InputUSD: "0.000003", OutputUSD: "0.000004" },
];

function routeDecision(overrides: Values): Values {
  return {
    Routes: routes,
    Quotes: quotes,
    Prices: prices,
    Denied: [],
    Denial: "",
    Selected: 0,
    ...overrides,
  };
}

function previewCard() {
  return screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
}

function follows(element: HTMLElement, later: HTMLElement) {
  return Boolean(
    element.compareDocumentPosition(later) & Node.DOCUMENT_POSITION_FOLLOWING,
  );
}

test("the decision preview surfaces the routing status before the candidate routes", async () => {
  let reply = routeDecision({ Selected: -1, Denial: "queue full" });
  let simulations = 0;
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [{ Name: "alpha", Routes: [] }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "simulate") {
      simulations += 1;
      return Response.json({
        requestId: `decision-${simulations}`,
        resultJson: JSON.stringify(reply),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });

  fireEvent.click(screen.getByRole("button", { name: "Simulate alpha" }));
  fireEvent.change(screen.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });

  async function simulate(next: Values) {
    reply = next;
    const request = `Request ID decision-${simulations + 1}`;
    fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
    expect(await screen.findByText(request)).toBeTruthy();
    await waitFor(() => {
      const button = screen.getByRole("button", {
        name: "Simulate routing",
      }) as HTMLButtonElement;
      expect(button.disabled).toBe(false);
    });
    return previewCard();
  }

  const denied = await simulate(
    routeDecision({ Selected: -1, Denial: "queue full" }),
  );
  const deniedStatus = within(denied)
    .getByText("Request refused")
    .closest(".notice") as HTMLElement;
  expect(deniedStatus.textContent).toContain("queue full");
  const deniedList = within(denied).getByRole("list", {
    name: "Candidate routes",
  });
  expect(follows(deniedStatus, deniedList)).toBe(true);
  const deniedItems = within(deniedList).getAllByRole("listitem");
  expect(deniedItems).toHaveLength(2);
  expect(within(deniedItems[0]).getByText("north / small")).toBeTruthy();
  expect(within(deniedItems[1]).getByText("south / large")).toBeTruthy();
  expect(within(deniedItems[0]).getByText("Candidate")).toBeTruthy();
  expect(within(deniedItems[1]).getByText("Candidate")).toBeTruthy();
  expect(within(denied).queryByText("Selected for execution")).toBeNull();
  const raw = within(denied).getByText("Raw JSON").closest("details")!;
  expect(follows(deniedStatus, raw)).toBe(true);
  expect(raw.querySelector("pre")?.textContent).toContain("queue full");

  const accepted = await simulate(routeDecision({ Selected: 1, Denial: "" }));
  const acceptedStatus = within(accepted)
    .getByText("Route selected for execution")
    .closest(".notice") as HTMLElement;
  expect(acceptedStatus.textContent).toContain("south / large");
  const acceptedList = within(accepted).getByRole("list", {
    name: "Candidate routes",
  });
  expect(follows(acceptedStatus, acceptedList)).toBe(true);
  const acceptedItems = within(acceptedList).getAllByRole("listitem");
  expect(acceptedItems).toHaveLength(2);
  expect(within(acceptedItems[0]).getByText("north / small")).toBeTruthy();
  expect(within(acceptedItems[0]).getByText("Candidate")).toBeTruthy();
  expect(within(acceptedItems[0]).getByText("Expected cost")).toBeTruthy();
  expect(within(acceptedItems[0]).getByText("$0.0012")).toBeTruthy();
  expect(within(acceptedItems[0]).getByText("Maximum cost")).toBeTruthy();
  expect(within(acceptedItems[0]).getByText("$0.0024")).toBeTruthy();
  expect(within(acceptedItems[1]).getByText("south / large")).toBeTruthy();
  expect(
    within(acceptedItems[1]).getByText("Selected for execution"),
  ).toBeTruthy();

  const noRoute = await simulate(
    routeDecision({
      Routes: [],
      Quotes: [],
      Prices: [],
      Denied: [
        { Provider: "north", Model: "small", Reasons: ["model_denied"] },
      ],
      Selected: -1,
      Denial: "no_eligible_route",
    }),
  );
  const noRouteStatus = within(noRoute)
    .getByText("Request refused")
    .closest(".notice") as HTMLElement;
  expect(noRouteStatus.textContent).toContain("no_eligible_route");
  expect(
    within(noRoute).queryByRole("heading", { name: "Candidate routes" }),
  ).toBeNull();
  expect(
    within(noRoute)
      .getByText("Raw JSON")
      .closest("details")!
      .querySelector("pre")?.textContent,
  ).toContain("no_eligible_route");
});
