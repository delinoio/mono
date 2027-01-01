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

/** Opens Aliases with two aliases. Each `simulate` reply names its alias. */
async function openAliases() {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [
      { Name: "alpha", Routes: [] },
      { Name: "beta", Routes: [] },
    ],
  };
  let requests = 0;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "simulate") {
      const { Model } = JSON.parse(inputJson) as Values;
      requests += 1;
      return Response.json({
        requestId: `request-${requests}`,
        resultJson: JSON.stringify({ Decision: `decision-of-${Model}` }),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for beta" });
}

const simulate = (name: string) =>
  fireEvent.click(
    within(
      screen
        .getByRole("list", { name: `Routes for ${name}` })
        .closest("article") as HTMLElement,
    ).getByRole("button", { name: `Simulate ${name}` }),
  );
const enter = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
const run = () =>
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));

test("choosing another alias removes the decision of the earlier one", async () => {
  await openAliases();
  simulate("alpha");
  enter("Virtual key ID", "vk_1");
  run();
  expect(
    (await screen.findAllByText(/decision-of-alpha/)).length,
  ).toBeGreaterThan(0);
  expect(screen.getByText("Request ID request-1")).toBeTruthy();

  fireEvent.click(screen.getByRole("tab", { name: /aliases/i }));
  simulate("beta");
  expect((screen.getByLabelText("Model alias") as HTMLInputElement).value).toBe(
    "beta",
  );
  expect(screen.queryAllByText(/decision-of-alpha/)).toEqual([]);
  expect(screen.queryByText("Request ID request-1")).toBeNull();
  expect(screen.getByText("Ready to simulate")).toBeTruthy();

  run();
  expect(
    (await screen.findAllByText(/decision-of-beta/)).length,
  ).toBeGreaterThan(0);
});

test("typing another alias or a rejected submission removes the decision", async () => {
  await openAliases();
  simulate("alpha");
  enter("Virtual key ID", "vk_1");
  run();
  expect(
    (await screen.findAllByText(/decision-of-alpha/)).length,
  ).toBeGreaterThan(0);

  enter("Model alias", "beta");
  expect(screen.queryAllByText(/decision-of-alpha/)).toEqual([]);
  run();
  expect(
    (await screen.findAllByText(/decision-of-beta/)).length,
  ).toBeGreaterThan(0);

  enter("Virtual key ID", "");
  enter("Virtual key ID", "  ");
  run();
  await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
  expect(screen.queryAllByText(/decision-of-beta/)).toEqual([]);
  expect(screen.getByText("Ready to simulate")).toBeTruthy();
});

test("the estimate action shows the pending state without renaming Simulate routing", async () => {
  let releaseQuote!: (response: Response) => void;
  const quote = new Promise<Response>((resolve) => {
    releaseQuote = resolve;
  });
  let estimateCalls = 0;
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
    if (action === "estimate") {
      estimateCalls += 1;
      if (estimateCalls === 1) return quote;
      return Response.json({
        requestId: "quote-denied",
        resultJson: JSON.stringify({
          Denial: "no_eligible_route",
          Selected: -1,
          Routes: [],
          Denied: [
            { Provider: "p", Model: "m", Reasons: ["key_holder_denied"] },
          ],
        }),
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
  simulate("alpha");
  enter("Virtual key ID", "vk_1");
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));

  const routing = screen.getByRole("button", {
    name: "Simulate routing",
  }) as HTMLButtonElement;
  const estimate = screen.getByRole("button", {
    name: "Estimating cost…",
  }) as HTMLButtonElement;
  expect(routing.disabled).toBe(true);
  expect(estimate.disabled).toBe(true);
  const preview = screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
  const status = within(preview.parentElement as HTMLElement).getByRole(
    "status",
  );
  expect(preview.contains(status)).toBe(false);
  expect(
    within(preview).getByRole("heading", { name: "Estimating cost…" }),
  ).toBeTruthy();
  expect(status.textContent).toBe("Estimating cost…");
  expect(preview.getAttribute("aria-busy")).toBe("true");
  expect(document.activeElement).toBe(preview);
  expect(within(preview).queryByText("Ready to simulate")).toBeNull();

  releaseQuote(
    Response.json({
      requestId: "quote-1",
      resultJson: JSON.stringify({ MicroUSD: 1234 }),
    }),
  );
  expect(await screen.findByText("Request ID quote-1")).toBeTruthy();
  expect(within(preview).queryByText("Estimating cost…")).toBeNull();
  expect(status.textContent).toBe("Cost estimate ready.");
  expect(preview.getAttribute("aria-busy")).toBe("false");
  expect(document.activeElement).toBe(preview);
  expect(screen.getByRole("button", { name: "Estimate cost" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Simulate routing" })).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));
  expect(await screen.findByText("Request ID quote-denied")).toBeTruthy();
  expect(status.textContent).toBe("No eligible route.");
  expect(preview.getAttribute("aria-busy")).toBe("false");
  expect(document.activeElement).toBe(preview);
});

test("the simulator announces the pending state and each decision outcome", async () => {
  let settle!: (payload: unknown) => void;
  let simulateCalls = 0;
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
      simulateCalls += 1;
      if (simulateCalls === 2) throw new Error("network interrupted");
      const id = `simulate-${simulateCalls}`;
      // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
      return new Promise<Response>((resolve) => {
        settle = (payload) =>
          resolve(
            Response.json({
              requestId: id,
              resultJson: JSON.stringify(payload),
            }),
          );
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
  simulate("alpha");
  enter("Virtual key ID", "vk_1");

  const preview = screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
  const routing = screen.getByRole("button", {
    name: "Simulate routing",
  }) as HTMLButtonElement;
  routing.focus();
  fireEvent.click(routing);
  const status = within(preview.parentElement as HTMLElement).getByRole(
    "status",
  );
  expect(preview.contains(status)).toBe(false);
  expect(status.textContent).toBe("Running…");
  expect(preview.getAttribute("aria-busy")).toBe("true");
  expect(document.activeElement).toBe(preview);

  settle({
    Selected: 0,
    Routes: [{ Provider: "p", Model: "m" }],
  });
  expect(await screen.findByText("Request ID simulate-1")).toBeTruthy();
  expect(status.textContent).toBe("Routing decision ready.");
  expect(preview.getAttribute("aria-busy")).toBe("false");
  expect(document.activeElement).toBe(preview);

  routing.focus();
  fireEvent.click(routing);
  expect(status.textContent).toBe("Running…");
  expect(await screen.findByRole("alert")).toBeTruthy();
  expect(status.textContent).toBe("");
  expect(screen.getByText("Ready to simulate")).toBeTruthy();

  routing.focus();
  fireEvent.click(routing);
  expect(status.textContent).toBe("Running…");
  expect(document.activeElement).toBe(preview);
  settle({
    Denial: "no_eligible_route",
    Selected: -1,
    Routes: [],
    Denied: [{ Provider: "p", Model: "m", Reasons: ["key_holder_denied"] }],
  });
  expect(await screen.findByText("Request ID simulate-3")).toBeTruthy();
  expect(status.textContent).toBe("No eligible route.");
  expect(preview.getAttribute("aria-busy")).toBe("false");
  expect(document.activeElement).toBe(preview);
});

test("the estimate preview shows quoted route costs as dollars and Raw JSON keeps micro-USD", async () => {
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
    if (action === "estimate") {
      return Response.json({
        requestId: "quote-2",
        resultJson: JSON.stringify({
          Routes: [
            { Provider: "vendor", Model: "small", Cost: 650000 },
            { Provider: "vendor", Model: "large", Cost: 1300000 },
          ],
          Quotes: [
            { Expected: 650000, Maximum: 650000, Known: true },
            { Expected: 1300000, Maximum: 1300000, Known: true },
          ],
          Selected: 1,
        }),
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
  simulate("alpha");
  enter("Virtual key ID", "vk_synthetic");
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));

  const preview = (
    await screen.findByRole("heading", { name: "Decision preview" })
  ).closest("article") as HTMLElement;
  const selected = (
    await within(preview).findByRole("heading", { name: "vendor / large" })
  ).closest("article") as HTMLElement;
  const selectedExpected = within(selected)
    .getByText("Expected cost")
    .closest("div") as HTMLElement;
  const selectedMaximum = within(selected)
    .getByText("Maximum cost")
    .closest("div") as HTMLElement;
  expect(within(selected).getByText("Selected route")).toBeTruthy();
  expect(within(selectedExpected).getByText("$1.30")).toBeTruthy();
  expect(within(selectedMaximum).getByText("$1.30")).toBeTruthy();

  const other = within(preview)
    .getByRole("heading", { name: "vendor / small" })
    .closest("article") as HTMLElement;
  const otherExpected = within(other)
    .getByText("Expected cost")
    .closest("div") as HTMLElement;
  expect(within(other).queryByText("Selected route")).toBeNull();
  expect(within(otherExpected).getByText("$0.65")).toBeTruthy();

  const raw = screen.getByText("Raw JSON").closest("details") as HTMLElement;
  expect(raw.textContent).toContain('"Expected": 1300000');
  expect(raw.textContent).toContain('"Maximum": 1300000');
  expect(raw.textContent).toContain('"Expected": 650000');
  expect(raw.textContent).toContain('"Selected": 1');
});
