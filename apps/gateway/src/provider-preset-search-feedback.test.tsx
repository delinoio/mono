// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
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

const presetStatus = () =>
  within(
    screen
      .getByRole("heading", { name: "Provider presets" })
      .closest("article")!,
  ).getByRole("status");

test("a preset search keeps focus and announces searching, no matches and failure", async () => {
  const manualEntries = [
    { ID: "manual-one", Name: "Manual one" },
    { ID: "manual-two", Name: "Manual two" },
  ];
  let finishEmptySearch!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const emptySearch = new Promise<Response>((resolve) => {
    finishEmptySearch = resolve;
  });
  const searches: Values[] = [];
  let searchCount = 0;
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
    "config.get": {},
    "provider.list": [
      { ID: "provider-one", Name: "Provider one" },
      { ID: "provider-two", Name: "Provider two" },
    ],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const request = JSON.parse(String(options?.body));
    if (request.action !== "catalog.search") {
      return Response.json({
        resultJson: JSON.stringify(results[request.action] ?? null),
      });
    }
    searches.push(JSON.parse(request.inputJson || "{}"));
    searchCount += 1;
    if (searchCount === 1) {
      return Response.json({ resultJson: JSON.stringify(manualEntries) });
    }
    if (searchCount === 2) return emptySearch;
    return Response.json(
      { code: "internal", message: "Private server message" },
      { status: 500, headers: { "X-Request-ID": "preset-search-failure" } },
    );
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/providers/presets");
  render(
    <LanguageProvider initial={{ lang: "en", messages: source }}>
      <Console />
    </LanguageProvider>,
  );

  expect(await screen.findByText("Manual one")).toBeTruthy();
  expect(screen.getByText("Manual two")).toBeTruthy();
  expect(presetStatus().textContent).toBe("");

  const input = screen.getByRole("searchbox", {
    name: "Search provider presets",
  });
  fireEvent.change(input, { target: { value: "nomatch" } });
  const button = screen.getByRole("button", { name: "Find presets" });
  button.focus();
  expect(document.activeElement).toBe(button);
  fireEvent.click(button);

  expect(button.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(button);
  expect(presetStatus().textContent).toBe("Searching…");
  expect(screen.queryByText("Manual one")).toBeNull();
  expect(screen.queryByText("Manual two")).toBeNull();
  expect(screen.queryByText("No matching provider presets found.")).toBeNull();

  // Activating the button while the search runs sends no extra request.
  fireEvent.click(button);
  expect(searches).toEqual([{}, { Query: "nomatch" }]);

  await act(async () => {
    finishEmptySearch(Response.json({ resultJson: JSON.stringify([]) }));
    await new Promise((resolve) => setTimeout(resolve, 20));
  });

  expect(presetStatus().textContent).toBe(
    "No matching provider presets found.",
  );
  expect(button.getAttribute("aria-disabled")).not.toBe("true");
  expect(document.activeElement).toBe(button);
  expect(screen.queryByRole("alert")).toBeNull();

  fireEvent.click(button);
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Request failed. Check its status before retrying. Request ID preset-search-failure",
  );
  expect(presetStatus().textContent).toBe("");
  expect(document.activeElement).toBe(button);
  expect(searches).toEqual([{}, { Query: "nomatch" }, { Query: "nomatch" }]);
});
