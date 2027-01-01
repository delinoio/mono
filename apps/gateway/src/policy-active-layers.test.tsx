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

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [],
  Teams: [],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [],
  Permissions: { w: ["manage_keys", "manage", "view"] },
};

function policyLayer(limits: Values = {}, key = "") {
  return {
    Key: key,
    Customer: "",
    Access: { Providers: null, Models: null },
    Limits: {
      RPM: 0,
      TPM: 0,
      Concurrency: 0,
      Requests: 0,
      Tokens: 0,
      Budget: 0,
      Windows: null,
      ...limits,
    },
    Guard: {
      Rules: null,
      AllowNames: null,
      DenyNames: null,
      AllowTypes: null,
      DenyTypes: null,
    },
    Priorities: null,
    TrustedCustomer: false,
  };
}

function row(label: string) {
  return screen.getByText(label).nextElementSibling!.textContent;
}

test("Policies count each contributing layer including the direct policy", async () => {
  const workspaceLayer = policyLayer({ Requests: 600 });
  const keyGrantLayer = policyLayer({ Tokens: 360 }, "alpha");
  const directLayer = policyLayer({ RPM: 77 }, "alpha");
  const policies: Record<string, Values> = {
    workspace: {
      Inherited: [workspaceLayer],
      Direct: policyLayer(),
      Effective: {},
      Limits: [workspaceLayer.Limits, policyLayer().Limits],
    },
    alpha: {
      Inherited: [workspaceLayer, keyGrantLayer],
      Direct: directLayer,
      Effective: {},
      Limits: [workspaceLayer.Limits, keyGrantLayer.Limits, directLayer.Limits],
    },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    let result: unknown;
    if (action === "identity.list") result = directory;
    else if (action === "key.list") result = [{ ID: "alpha", Name: "Alpha" }];
    else if (action === "policy.get") {
      const { Key } = JSON.parse(String(inputJson || "{}")) as Values;
      result = policies[Key === "alpha" ? "alpha" : "workspace"];
    }
    return Response.json({ resultJson: JSON.stringify(result ?? null) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/policies");
  render(<Console />);
  await screen.findByText("Effective limits");

  expect(
    screen.getByText("Inheritance breakdown & Raw JSON (1 layer active)"),
  ).toBeTruthy();

  fireEvent.click(
    screen.getByRole("button", { name: "Virtual key effective" }),
  );
  await screen.findByRole("option", { name: "Alpha (alpha)" });
  fireEvent.change(screen.getByLabelText("Select virtual key to inspect"), {
    target: { value: "alpha" },
  });
  await waitFor(() => expect(screen.queryByText("Loading policy…")).toBeNull());

  const summary = screen.getByText(
    "Inheritance breakdown & Raw JSON (3 layers active)",
  );
  expect(row("Request cap")).toBe("600 requests");
  expect(row("Token cap")).toBe("360 tokens");
  expect(row("Requests / min (RPM)")).toBe("77");

  fireEvent.click(summary);
  expect(document.body.textContent).toContain('"RPM": 77');
});
