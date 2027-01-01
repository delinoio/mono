// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/** Opens the Models catalog with an owner account and records model.set. */
function openModels() {
  const dispatched: Values[] = [];
  const results: Record<string, unknown> = {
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
    "model.list": [{ Provider: "alpha", ID: "alpha-model" }],
    "model.review": [],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "model.set") {
      dispatched.push(JSON.parse(String(inputJson)));
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  return dispatched;
}

test("the model form rejects itself as its recommended replacement", async () => {
  const dispatched = openModels();
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Update model" }),
  );
  fireEvent.change(screen.getByLabelText(/^Provider name/), {
    target: { value: "Alpha" },
  });
  fireEvent.change(screen.getByLabelText(/^Upstream model ID/), {
    target: { value: "New" },
  });
  const replacement = screen.getByLabelText<HTMLInputElement>(
    /^Recommended replacement/,
  );
  fireEvent.change(replacement, { target: { value: "New" } });
  replacement.focus();
  fireEvent.submit(replacement.closest("form")!);

  expect(screen.getByRole("alert").textContent).toBe(
    "The replacement must be the ID of a different model.",
  );
  expect(document.activeElement).toBe(replacement);
  expect(dispatched).toEqual([]);
});
