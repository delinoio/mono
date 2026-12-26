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

/** Signs in on Policies with `Effective` as the lists of both scopes. */
async function openPolicies(Models: List, Providers: List) {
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
    "policy.get": { Effective: { Models, Providers } },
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
