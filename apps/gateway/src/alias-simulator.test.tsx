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
async function openAliases(estimateGate?: Promise<void>) {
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
    if (action === "estimate") {
      await estimateGate;
      return Response.json({
        requestId: "estimate-1",
        resultJson: JSON.stringify({ Cost: 0.01 }),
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
    ).getByRole("button", { name: "Simulate" }),
  );
const enter = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
const run = () =>
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));

test("a pending estimate shows progress on Estimate cost, not Simulate routing", async () => {
  let releaseEstimate!: () => void;
  const estimateGate = new Promise<void>((resolve) => {
    releaseEstimate = resolve;
  });
  await openAliases(estimateGate);
  simulate("alpha");
  enter("Virtual key ID", "vk_1");
  fireEvent.click(screen.getByRole("button", { name: "Estimate cost" }));

  const estimating = (await screen.findByRole("button", {
    name: "Estimating…",
  })) as HTMLButtonElement;
  expect(estimating.disabled).toBe(true);
  expect(
    (
      screen.getByRole("button", {
        name: "Simulate routing",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
  expect(screen.queryByRole("button", { name: "Running…" })).toBeNull();

  releaseEstimate();
  await screen.findByText("Request ID estimate-1");
  expect(screen.queryByRole("button", { name: "Estimating…" })).toBeNull();
  expect(screen.getByRole("button", { name: "Estimate cost" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Simulate routing" })).toBeTruthy();
});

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
