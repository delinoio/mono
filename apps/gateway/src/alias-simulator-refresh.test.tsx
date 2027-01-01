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
  window.localStorage.clear();
  rs.restoreAllMocks();
});

const directory: Values = {
  Actor: "owner",
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Permissions: { w: ["view", "use"] },
};

function aliasList(provider: string): Values[] {
  return [
    {
      Name: "alpha",
      Routes: [{ Provider: provider, Model: "small", Key: `key-${provider}` }],
    },
  ];
}

function routeDecision(provider: string): Values {
  return {
    Routes: [
      {
        Provider: provider,
        Model: "small",
        Key: `key-${provider}`,
        Cost: 1200,
      },
    ],
    Quotes: [{ Expected: 1200, Maximum: 2400, Known: true }],
    Prices: [{ InputUSD: "0.000001", OutputUSD: "0.000002" }],
    Denied: [],
    Denial: "",
    Selected: 0,
  };
}

function previewCard() {
  return screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
}

test("a refresh that replaces the alias routes removes the earlier decision", async () => {
  let aliases = aliasList("north");
  let aliasListCalls = 0;
  let simulations = 0;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "alias.list") {
      aliasListCalls += 1;
      return Response.json({ resultJson: JSON.stringify(aliases) });
    }
    if (action === "simulate") {
      simulations += 1;
      const provider = String(
        (aliases[0].Routes as Values[])[0]?.Provider ?? "",
      );
      return Response.json({
        requestId: `decision-${simulations}`,
        resultJson: JSON.stringify(routeDecision(provider)),
      });
    }
    if (action === "identity.list")
      return Response.json({ resultJson: JSON.stringify(directory) });
    return Response.json({ resultJson: JSON.stringify([]) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });

  fireEvent.click(screen.getByRole("button", { name: "Simulate alpha" }));
  fireEvent.change(screen.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID decision-1")).toBeTruthy();
  expect(
    within(previewCard()).getAllByText("north / small").length,
  ).toBeGreaterThan(0);

  const beforeUnchanged = aliasListCalls;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(aliasListCalls).toBe(beforeUnchanged + 1));
  await waitFor(() =>
    expect(
      within(previewCard()).getAllByText("north / small").length,
    ).toBeGreaterThan(0),
  );
  expect(screen.getByText("Request ID decision-1")).toBeTruthy();

  aliases = aliasList("west");
  const beforeChanged = aliasListCalls;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(aliasListCalls).toBe(beforeChanged + 1));
  await waitFor(() =>
    expect(within(previewCard()).queryAllByText("north / small")).toEqual([]),
  );
  expect(screen.queryByText("Request ID decision-1")).toBeNull();
  expect(screen.getByText("Ready to simulate")).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: /aliases/i }));
  await screen.findByRole("tab", { name: /aliases/i, selected: true });
  const cardRoutes = screen.getByRole("list", { name: "Routes for alpha" });
  await waitFor(() =>
    expect(
      within(cardRoutes).getAllByText("west / small").length,
    ).toBeGreaterThan(0),
  );
  expect(within(cardRoutes).queryAllByText("north / small")).toEqual([]);

  window.history.back();
  await screen.findByRole("tab", { name: /simulator/i, selected: true });
  expect(
    (screen.getByLabelText("Virtual key ID") as HTMLInputElement).value,
  ).toBe("vk_1");
  expect((screen.getByLabelText("Model alias") as HTMLInputElement).value).toBe(
    "alpha",
  );
  expect(screen.queryByText("Request ID decision-1")).toBeNull();
  expect(screen.getByText("Ready to simulate")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID decision-2")).toBeTruthy();
  expect(
    within(previewCard()).getAllByText("west / small").length,
  ).toBeGreaterThan(0);
  expect(within(previewCard()).queryAllByText("north / small")).toEqual([]);
});

test("a refresh that replaces the alias routes drops a pending decision", async () => {
  let aliases = aliasList("north");
  let aliasListCalls = 0;
  let simulations = 0;
  let releaseFirst!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const firstDecision = new Promise<Response>((resolve) => {
    releaseFirst = resolve;
  });
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "alias.list") {
      aliasListCalls += 1;
      return Response.json({ resultJson: JSON.stringify(aliases) });
    }
    if (action === "simulate") {
      simulations += 1;
      if (simulations === 1) return firstDecision;
      return Response.json({
        requestId: `decision-${simulations}`,
        resultJson: JSON.stringify(routeDecision("west")),
      });
    }
    if (action === "identity.list")
      return Response.json({ resultJson: JSON.stringify(directory) });
    return Response.json({ resultJson: JSON.stringify([]) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });

  fireEvent.click(screen.getByRole("button", { name: "Simulate alpha" }));
  fireEvent.change(screen.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(screen.getByRole("button", { name: "Running…" })).toBeTruthy();

  aliases = aliasList("west");
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(aliasListCalls).toBe(2));
  fireEvent.click(screen.getByRole("tab", { name: /aliases/i }));
  const cardRoutes = await screen.findByRole("list", {
    name: "Routes for alpha",
  });
  await waitFor(() =>
    expect(
      within(cardRoutes).getAllByText("west / small").length,
    ).toBeGreaterThan(0),
  );
  fireEvent.click(screen.getByRole("tab", { name: /simulator/i }));
  await screen.findByRole("button", { name: "Running…" });

  releaseFirst(
    Response.json({
      requestId: "decision-1",
      resultJson: JSON.stringify(routeDecision("north")),
    }),
  );
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Simulate routing" }),
    ).toBeTruthy(),
  );
  expect(screen.queryByText("Request ID decision-1")).toBeNull();
  expect(screen.getByText("Ready to simulate")).toBeTruthy();
  expect(within(previewCard()).queryAllByText("north / small")).toEqual([]);

  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText("Request ID decision-2")).toBeTruthy();
  expect(
    within(previewCard()).getAllByText("west / small").length,
  ).toBeGreaterThan(0);
  expect(within(previewCard()).queryAllByText("north / small")).toEqual([]);
});
